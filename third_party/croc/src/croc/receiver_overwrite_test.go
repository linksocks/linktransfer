package croc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/models"
	"github.com/linksocks/linktransfer/third_party/croc/src/tcp"
)

// startPrivateRelay runs a dedicated relay so these tests do not share room
// state with the rest of the suite.
func startPrivateRelay(t *testing.T, controlPort, dataPort string) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go tcp.RunCtx(ctx, "debug", "127.0.0.1", controlPort, "pass123", dataPort)
	go tcp.RunCtx(ctx, "debug", "127.0.0.1", dataPort, "pass123")
	time.Sleep(200 * time.Millisecond)
}

func newOverwriteGuardPair(t *testing.T, ctx context.Context, controlPort string, receiverOverwrite bool) (*Client, *Client) {
	t.Helper()

	secret := fmt.Sprintf("overwrite-guard-%d", time.Now().UnixNano())

	sender, err := NewCtx(ctx, Options{
		IsSender:      true,
		SharedSecret:  secret,
		Debug:         false,
		RelayAddress:  "127.0.0.1:" + controlPort,
		RelayPorts:    []string{controlPort},
		RelayPassword: "pass123",
		NoPrompt:      true,
		DisableLocal:  true,
		Curve:         "siec",
		Overwrite:     true,
	})
	if err != nil {
		t.Fatal(err)
	}

	receiver, err := NewCtx(ctx, Options{
		IsSender:      false,
		SharedSecret:  secret,
		Debug:         false,
		RelayAddress:  "127.0.0.1:" + controlPort,
		RelayPassword: "pass123",
		NoPrompt:      true,
		DisableLocal:  true,
		Curve:         "siec",
		Overwrite:     receiverOverwrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	return sender, receiver
}

func sendAndReceive(t *testing.T, sender, receiver *Client, source string) (sendErr, recvErr error) {
	t.Helper()

	filesInfo, emptyFolders, totalNumberFolders, errGet := GetFilesInfo([]string{source}, false, false, []string{})
	if errGet != nil {
		t.Fatalf("failed to get file info: %v", errGet)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		sendErr = sender.Send(filesInfo, emptyFolders, totalNumberFolders)
	}()
	time.Sleep(100 * time.Millisecond)
	go func() {
		defer wg.Done()
		recvErr = receiver.Receive()
	}()
	wg.Wait()
	return sendErr, recvErr
}

func TestCrocEmptyFolderPreservesExistingContentsWithOverwrite(t *testing.T) {
	startPrivateRelay(t, "8405", "8406")
	targetName := fmt.Sprintf("croc-empty-folder-%d", time.Now().UnixNano())
	if err := os.Mkdir(targetName, 0o755); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(targetName)
	existing := filepath.Join(targetName, "keep.txt")
	if err := os.WriteFile(existing, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), targetName)
	if err := os.Mkdir(source, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sender, receiver := newOverwriteGuardPair(t, ctx, "8405", true)
	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	if sendErr != nil || recvErr != nil {
		t.Fatalf("transfer failed: send=%v recv=%v", sendErr, recvErr)
	}
	got, err := os.ReadFile(existing)
	if err != nil || string(got) != "keep" {
		t.Fatalf("existing directory contents = %q, error = %v", got, err)
	}
}

func TestCrocEmptyFileKeepsExistingWithoutPermission(t *testing.T) {
	startPrivateRelay(t, "8391", "8392")

	targetName := "croc-overwrite-guard-test.txt"
	defer os.Remove(targetName)

	emptySource := filepath.Join(t.TempDir(), targetName)
	if err := os.WriteFile(emptySource, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetName, []byte("valuable existing content"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The overwrite prompt reads stdin; EOF is the "no" answer.
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	origStdin := os.Stdin
	os.Stdin = devNull
	defer func() {
		os.Stdin = origStdin
		devNull.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sender, receiver := newOverwriteGuardPair(t, ctx, "8391", false)
	sendErr, recvErr := sendAndReceive(t, sender, receiver, emptySource)
	if sendErr != nil || recvErr != nil {
		t.Fatalf("transfer failed: send=%v recv=%v", sendErr, recvErr)
	}

	content, errRead := os.ReadFile(targetName)
	if errRead != nil {
		t.Fatal(errRead)
	}
	if string(content) != "valuable existing content" {
		t.Fatalf("existing file was overwritten without permission: %q", string(content))
	}
}

func TestCrocEmptyFileOverwritesWithFlag(t *testing.T) {
	startPrivateRelay(t, "8393", "8394")

	targetName := "croc-overwrite-flag-test.txt"
	defer os.Remove(targetName)

	emptySource := filepath.Join(t.TempDir(), targetName)
	if err := os.WriteFile(emptySource, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetName, []byte("old content"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sender, receiver := newOverwriteGuardPair(t, ctx, "8393", true)
	sendErr, recvErr := sendAndReceive(t, sender, receiver, emptySource)
	if sendErr != nil || recvErr != nil {
		t.Fatalf("transfer failed: send=%v recv=%v", sendErr, recvErr)
	}

	stat, errStat := os.Stat(targetName)
	if errStat != nil {
		t.Fatal(errStat)
	}
	if stat.Size() != 0 {
		t.Fatalf("expected the target to be replaced by the empty file, size = %d", stat.Size())
	}
}

func TestCrocOverwriteReplacesEveryChunk(t *testing.T) {
	startPrivateRelay(t, "8401", "8402")

	targetName := fmt.Sprintf("croc-overwrite-chunks-%d.bin", time.Now().UnixNano())
	defer os.Remove(targetName)

	chunkSize := models.TCP_BUFFER_SIZE / 2
	sourceData := bytes.Repeat([]byte("s"), chunkSize*2)
	targetData := make([]byte, len(sourceData))
	copy(targetData[chunkSize:], bytes.Repeat([]byte("o"), chunkSize))
	source := filepath.Join(t.TempDir(), targetName)
	if err := os.WriteFile(source, sourceData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetName, targetData, 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sender, receiver := newOverwriteGuardPair(t, ctx, "8401", true)
	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	if sendErr != nil || recvErr != nil {
		t.Fatalf("transfer failed: send=%v recv=%v", sendErr, recvErr)
	}
	actual, err := os.ReadFile(targetName)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, sourceData) {
		t.Fatal("--overwrite left chunks from the existing file")
	}
}

func TestCrocOverwriteDoesNotFollowExistingSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires platform privileges")
	}
	startPrivateRelay(t, "8403", "8404")

	targetName := fmt.Sprintf("croc-overwrite-symlink-%d.txt", time.Now().UnixNano())
	defer os.Remove(targetName)
	outsidePath := filepath.Join(t.TempDir(), "protected.txt")
	if err := os.WriteFile(outsidePath, []byte("protected"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsidePath, targetName); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	sourceData := []byte("replacement payload")
	source := filepath.Join(t.TempDir(), targetName)
	if err := os.WriteFile(source, sourceData, 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sender, receiver := newOverwriteGuardPair(t, ctx, "8403", true)
	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	if sendErr != nil || recvErr != nil {
		t.Fatalf("transfer failed: send=%v recv=%v", sendErr, recvErr)
	}
	actual, err := os.ReadFile(targetName)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, sourceData) {
		t.Fatalf("received file = %q, want %q", actual, sourceData)
	}
	outsideContent, err := os.ReadFile(outsidePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(outsideContent) != "protected" {
		t.Fatalf("outside symlink target was modified: %q", outsideContent)
	}
}

func TestCrocReceiveLocalFileErrorReturns(t *testing.T) {
	startPrivateRelay(t, "8395", "8396")

	targetName := fmt.Sprintf("croc-local-error-test-%d.txt", time.Now().UnixNano())
	if err := os.Mkdir(targetName, 0o755); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(targetName)
	source := filepath.Join(t.TempDir(), targetName)
	if err := os.WriteFile(source, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sender, receiver := newOverwriteGuardPair(t, ctx, "8395", true)
	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)

	var fileErr *FileOperationError
	if !errors.As(recvErr, &fileErr) || fileErr.Operation != "inspect file" || fileErr.Path != targetName {
		t.Fatalf("receive error = %v, want a typed output inspection error", recvErr)
	}
	if info, err := os.Lstat(targetName); err != nil || !info.IsDir() {
		t.Fatalf("existing directory was not preserved: %v, %v", info, err)
	}
	if sendErr == nil || !strings.Contains(sendErr.Error(), "local file operation failed") {
		t.Fatalf("send error = %v, want the receiver's local file error", sendErr)
	}
}

func TestCrocReceiveWriteErrorReturns(t *testing.T) {
	startPrivateRelay(t, "8397", "8398")
	targetName := fmt.Sprintf("croc-write-error-test-%d.txt", time.Now().UnixNano())
	defer os.Remove(targetName)

	source := filepath.Join(t.TempDir(), targetName)
	if err := os.WriteFile(source, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sender, receiver := newOverwriteGuardPair(t, ctx, "8397", true)
	cause := errors.New("no space left on device")
	receiver.fileOps.writeAt = func(*os.File, []byte, int64) (int, error) {
		return 0, cause
	}

	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	var fileErr *FileOperationError
	if !errors.As(recvErr, &fileErr) || fileErr.Operation != "write file" {
		t.Fatalf("receive error = %v, want a typed local write error", recvErr)
	}
	if !errors.Is(recvErr, cause) {
		t.Fatalf("receive error = %v, want cause %v", recvErr, cause)
	}
	if sendErr == nil || !strings.Contains(sendErr.Error(), "local file operation failed") {
		t.Fatalf("send error = %v, want the receiver's local file error", sendErr)
	}
}

func TestCrocReceiveCloseErrorReturns(t *testing.T) {
	startPrivateRelay(t, "8399", "8400")
	targetName := fmt.Sprintf("croc-close-error-test-%d.txt", time.Now().UnixNano())
	defer os.Remove(targetName)

	source := filepath.Join(t.TempDir(), targetName)
	if err := os.WriteFile(source, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sender, receiver := newOverwriteGuardPair(t, ctx, "8399", true)
	cause := errors.New("flush failed")
	receiver.fileOps.close = func(file *os.File) error {
		if err := file.Close(); err != nil {
			return err
		}
		return cause
	}

	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	var fileErr *FileOperationError
	if !errors.As(recvErr, &fileErr) || fileErr.Operation != "close file" {
		t.Fatalf("receive error = %v, want a typed local close error", recvErr)
	}
	if !errors.Is(recvErr, cause) {
		t.Fatalf("receive error = %v, want cause %v", recvErr, cause)
	}
	if sendErr == nil || !strings.Contains(sendErr.Error(), "local file operation failed") {
		t.Fatalf("send error = %v, want the receiver's local file error", sendErr)
	}
}
