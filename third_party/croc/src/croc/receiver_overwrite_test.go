package croc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

func TestCrocReceiveLocalFileErrorReturns(t *testing.T) {
	startPrivateRelay(t, "8395", "8396")

	targetName := "croc-local-error-test.txt"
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

	filesInfo, emptyFolders, totalNumberFolders, errGet := GetFilesInfo([]string{source}, false, false, []string{})
	if errGet != nil {
		t.Fatalf("failed to get file info: %v", errGet)
	}

	var sendWg sync.WaitGroup
	sendWg.Add(1)
	go func() {
		defer sendWg.Done()
		_ = sender.Send(filesInfo, emptyFolders, totalNumberFolders)
	}()

	recvDone := make(chan error, 1)
	go func() { recvDone <- receiver.Receive() }()

	var recvErr error
	select {
	case recvErr = <-recvDone:
	case <-time.After(20 * time.Second):
		cancel()
		sendWg.Wait()
		t.Fatal("receiver did not return after the local file error")
	}
	cancel()

	sendDone := make(chan struct{})
	go func() {
		sendWg.Wait()
		close(sendDone)
	}()
	select {
	case <-sendDone:
	case <-time.After(10 * time.Second):
		t.Fatal("sender did not stop after the transfer was torn down")
	}

	if recvErr == nil || !strings.Contains(recvErr.Error(), "could not create") {
		t.Fatalf("receive error = %v, want a local file creation error", recvErr)
	}
}
