package linktransfer

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linksocks/linksocks/linksocks"
	"github.com/linksocks/linktransfer/third_party/croc/src/models"
)

const e2eTunnelToken = "lt-e2e-tunnel"

func startLocalWSRelay(t *testing.T) string {
	t.Helper()
	return startLocalWSRelayWithDirect(t, false)
}

func startLocalWSRelayWithDirect(t *testing.T, direct bool) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve ws port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	srv := linksocks.NewLinkSocksServer(linksocks.DefaultServerOption().
		WithWSHost("127.0.0.1").
		WithWSPort(port).
		WithDirectEnable(direct).
		WithLogger(newLinksocksLogger(false)))
	if err := srv.WaitReady(ctx, 10*time.Second); err != nil {
		cancel()
		t.Fatalf("start local ws relay: %v", err)
	}
	if _, err := srv.AddReverseToken(&linksocks.ReverseTokenOptions{
		Token:                e2eTunnelToken,
		AllowManageConnector: true,
	}); err != nil {
		cancel()
		t.Fatalf("register tunnel token: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		srv.Close()
	})
	return fmt.Sprintf("ws://127.0.0.1:%d", port)
}

type e2eResult struct {
	sendErr error
	recvErr error
}

func assertWorkingDirectory(t *testing.T, want string) {
	t.Helper()
	got, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	got, err = filepath.EvalSymlinks(got)
	if err != nil {
		t.Fatal(err)
	}
	want, err = filepath.EvalSymlinks(want)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("working directory = %q, want %q", got, want)
	}
}

func runE2ETransfer(t *testing.T, wsURL, code string, sendArgs, recvArgs []string) e2eResult {
	t.Helper()

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Setenv("LINKSOCKS_TOKEN", e2eTunnelToken)

	common := []string{"--url", wsURL, "--code", code, "--direct-mode", "relay-only"}
	sendCmd := newSendCmd(ctx)
	sendCmd.SetArgs(append(common, sendArgs...))
	recvCmd := newRecvCmd(ctx)
	recvCmd.SetArgs(append(common, recvArgs...))

	sendCh := make(chan error, 1)
	recvCh := make(chan error, 1)
	go func() { sendCh <- sendCmd.Execute() }()
	time.Sleep(500 * time.Millisecond)
	go func() { recvCh <- recvCmd.Execute() }()

	var res e2eResult
	deadline := time.Now().Add(60 * time.Second)
	for completed := 0; completed < 2; {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("e2e transfer timed out (send: %v, recv: %v)", res.sendErr, res.recvErr)
		}
		select {
		case res.sendErr = <-sendCh:
			completed++
		case res.recvErr = <-recvCh:
			completed++
		case <-time.After(time.Second):
		}
	}
	assertWorkingDirectory(t, workDir)
	return res
}

func newE2ECode() string {
	return fmt.Sprintf("e2e-%d", time.Now().UnixNano()%100000000)
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func findFile(t *testing.T, root, name string) string {
	t.Helper()
	found := ""
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && info.Name() == name {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if found == "" {
		t.Fatalf("file %q not found under %s", name, root)
	}
	return found
}

func findFileOrEmpty(root, name string) string {
	found := ""
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && info.Name() == name {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func assertRecvFile(t *testing.T, root, name, want string) {
	t.Helper()
	got, err := os.ReadFile(findFile(t, root, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	if string(got) != want {
		t.Fatalf("%s content = %q, want %q", name, got, want)
	}
}

func TestE2EFileTransfer(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	code := newE2ECode()

	srcFile := filepath.Join(t.TempDir(), "payload.bin")
	payload := strings.Repeat("e2e-payload\n", 65536) // ~800KB
	mustWriteFile(t, srcFile, payload)

	recvDir := filepath.Join(t.TempDir(), "out")

	res := runE2ETransfer(t, wsURL, code, []string{srcFile}, []string{"--out", recvDir})
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("transfer failed: send=%v recv=%v", res.sendErr, res.recvErr)
	}

	got, err := os.ReadFile(filepath.Join(recvDir, "payload.bin"))
	if err != nil {
		t.Fatalf("received file missing: %v", err)
	}
	if string(got) != payload {
		t.Fatal("received content mismatch")
	}
}

func TestE2EFileTransferMaxThreads(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	code := newE2ECode()
	src := filepath.Join(t.TempDir(), "payload.bin")
	payload := make([]byte, models.TCP_BUFFER_SIZE/2*(maxThreads+1))
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	recvDir := t.TempDir()
	threads := fmt.Sprint(maxThreads)
	res := runE2ETransfer(t, wsURL, code, []string{"--threads", threads, src}, []string{"--threads", threads, "--out", recvDir})
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("transfer failed: send=%v recv=%v", res.sendErr, res.recvErr)
	}
	got, err := os.ReadFile(filepath.Join(recvDir, "payload.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("received content mismatch: %v", err)
	}
}

func TestE2EZipFolder(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	code := newE2ECode()

	dataDir := filepath.Join(t.TempDir(), "data")
	mustWriteFile(t, filepath.Join(dataDir, "a.txt"), "aaa")
	mustWriteFile(t, filepath.Join(dataDir, "sub", "b.txt"), "bbb")

	recvDir := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(recvDir, 0o755); err != nil {
		t.Fatal(err)
	}

	res := runE2ETransfer(t, wsURL, code, []string{"--zip", dataDir}, []string{"--out", recvDir})
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("zip transfer failed: send=%v recv=%v", res.sendErr, res.recvErr)
	}

	assertRecvFile(t, recvDir, "a.txt", "aaa")
	assertRecvFile(t, recvDir, "b.txt", "bbb")
}

func TestE2EZipHonorsExcludeAndGitIgnore(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	code := newE2ECode()
	dataDir := filepath.Join(t.TempDir(), "data")
	mustWriteFile(t, filepath.Join(dataDir, "keep.txt"), "keep")
	mustWriteFile(t, filepath.Join(dataDir, "skip.log"), "skip")
	mustWriteFile(t, filepath.Join(dataDir, "ignored.tmp"), "ignored")
	mustWriteFile(t, filepath.Join(dataDir, ".gitignore"), "ignored.tmp\n")
	recvDir := t.TempDir()

	res := runE2ETransfer(t, wsURL, code, []string{"--zip", "--git", "--exclude", "skip.log", dataDir}, []string{"--out", recvDir})
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("zip transfer failed: send=%v recv=%v", res.sendErr, res.recvErr)
	}
	assertRecvFile(t, recvDir, "keep.txt", "keep")
	if path := findFileOrEmpty(recvDir, "skip.log"); path != "" {
		t.Fatalf("excluded file was transferred in zip: %s", path)
	}
	if path := findFileOrEmpty(recvDir, "ignored.tmp"); path != "" {
		t.Fatalf("gitignored file was transferred in zip: %s", path)
	}
}

func TestE2EExclude(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	code := newE2ECode()

	dataDir := filepath.Join(t.TempDir(), "data")
	mustWriteFile(t, filepath.Join(dataDir, "keep.txt"), "keep")
	mustWriteFile(t, filepath.Join(dataDir, "skip.log"), "skip")

	recvDir := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(recvDir, 0o755); err != nil {
		t.Fatal(err)
	}

	res := runE2ETransfer(t, wsURL, code, []string{"--exclude", "skip", dataDir}, []string{"--out", recvDir})
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("exclude transfer failed: send=%v recv=%v", res.sendErr, res.recvErr)
	}

	assertRecvFile(t, recvDir, "keep.txt", "keep")
	if p := findFileOrEmpty(recvDir, "skip.log"); p != "" {
		t.Fatalf("excluded file was transferred: %s", p)
	}
}

func TestE2ERecvStdout(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	code := newE2ECode()

	srcFile := filepath.Join(t.TempDir(), "hello.txt")
	mustWriteFile(t, srcFile, "hello e2e\n")

	recvDir := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(recvDir, 0o755); err != nil {
		t.Fatal(err)
	}

	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = origStdout })

	outCh := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(r)
		outCh <- b
	}()

	res := runE2ETransfer(t, wsURL, code, []string{srcFile}, []string{"--out", recvDir, "--stdout"})
	w.Close()
	got := <-outCh

	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("stdout transfer failed: send=%v recv=%v", res.sendErr, res.recvErr)
	}
	if string(got) != "hello e2e\n" {
		t.Fatalf("stdout content = %q, want %q", got, "hello e2e\n")
	}
	entries, err := os.ReadDir(recvDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("stdout mode should not leave files, found: %v", entries)
	}
}

func TestE2ERecvBeforeSend(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	code := newE2ECode()

	srcFile := filepath.Join(t.TempDir(), "payload.bin")
	payload := strings.Repeat("recv-first\n", 4096)
	mustWriteFile(t, srcFile, payload)

	recvDir := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(recvDir, 0o755); err != nil {
		t.Fatal(err)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Setenv("LINKSOCKS_TOKEN", e2eTunnelToken)

	common := []string{"--url", wsURL, "--code", code, "--direct-mode", "relay-only"}
	recvCmd := newRecvCmd(ctx)
	recvCmd.SetArgs(append(common, code, "--out", recvDir))
	sendCmd := newSendCmd(ctx)
	sendCmd.SetArgs(append(common, srcFile))

	recvCh := make(chan error, 1)
	sendCh := make(chan error, 1)
	go func() { recvCh <- recvCmd.Execute() }()
	time.Sleep(2 * time.Second)
	go func() { sendCh <- sendCmd.Execute() }()

	var res e2eResult
	deadline := time.Now().Add(60 * time.Second)
	for completed := 0; completed < 2; {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("recv-first transfer timed out (send: %v, recv: %v)", res.sendErr, res.recvErr)
		}
		select {
		case res.sendErr = <-sendCh:
			completed++
		case res.recvErr = <-recvCh:
			completed++
		case <-time.After(time.Second):
		}
	}
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("recv-first transfer failed: send=%v recv=%v", res.sendErr, res.recvErr)
	}

	got, err := os.ReadFile(filepath.Join(recvDir, "payload.bin"))
	if err != nil {
		t.Fatalf("received file missing: %v", err)
	}
	if string(got) != payload {
		t.Fatal("received content mismatch")
	}
}

func TestE2EEmptyFileKeepsExistingFile(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	code := newE2ECode()

	srcFile := filepath.Join(t.TempDir(), "important.txt")
	mustWriteFile(t, srcFile, "")

	recvDir := t.TempDir()
	destination := filepath.Join(recvDir, "important.txt")
	mustWriteFile(t, destination, "existing valuable content")

	// The overwrite prompt reads stdin; EOF is the "no" answer.
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	origStdin := os.Stdin
	os.Stdin = devNull
	t.Cleanup(func() {
		os.Stdin = origStdin
		devNull.Close()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t.Setenv("LINKSOCKS_TOKEN", e2eTunnelToken)

	common := []string{"--url", wsURL, "--code", code, "--direct-mode", "relay-only"}
	sendCmd := newSendCmd(ctx)
	sendCmd.SetArgs(append(common, srcFile))
	recvCmd := newRecvCmd(ctx)
	recvCmd.SetArgs(append(common, code, "--out", recvDir))

	sendCh := make(chan error, 1)
	go func() { sendCh <- sendCmd.Execute() }()
	time.Sleep(500 * time.Millisecond)

	// The receiver declines to overwrite and finishes. The sender stays
	// available for another receiver by design, so only the receiver's
	// result is checked.
	recvDone := make(chan error, 1)
	go func() { recvDone <- recvCmd.Execute() }()

	select {
	case err := <-recvDone:
		if err != nil {
			t.Fatalf("receiver failed: %v", err)
		}
	case <-time.After(20 * time.Second):
		cancel()
		t.Fatal("receiver did not finish after skipping the file")
	}

	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "existing valuable content" {
		t.Fatalf("existing file was replaced without --overwrite or a prompt: got %q", got)
	}

	cancel()
	select {
	case <-sendCh:
	case <-time.After(15 * time.Second):
		t.Fatal("sender did not stop after cancellation")
	}
}

func TestE2ERecvStopsOnLocalFileError(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	code := newE2ECode()

	srcFile := filepath.Join(t.TempDir(), "payload.bin")
	mustWriteFile(t, srcFile, "payload")

	recvDir := t.TempDir()
	// The destination path is an existing directory, so writing the file
	// fails permanently.
	if err := os.Mkdir(filepath.Join(recvDir, "payload.bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t.Setenv("LINKSOCKS_TOKEN", e2eTunnelToken)

	common := []string{"--url", wsURL, "--code", code, "--direct-mode", "relay-only"}
	sendCmd := newSendCmd(ctx)
	sendCmd.SetArgs(append(common, srcFile))
	recvCmd := newRecvCmd(ctx)
	recvCmd.SetArgs(append(common, code, "--out", recvDir, "--overwrite"))

	sendCh := make(chan error, 1)
	go func() { sendCh <- sendCmd.Execute() }()
	time.Sleep(500 * time.Millisecond)

	started := time.Now()
	recvErr := recvCmd.Execute()
	if !isLocalWriteError(recvErr) {
		t.Fatalf("receive error = %v, want a typed local file error", recvErr)
	}
	if time.Since(started) > 10*time.Second {
		t.Fatalf("receiver took too long to report the local file error: %s", time.Since(started))
	}

	select {
	case sendErr := <-sendCh:
		if !isRemoteLocalFileError(sendErr) {
			t.Fatalf("send error = %v, want the receiver's local file error", sendErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sender kept waiting for a receiver after a local file failure")
	}
}
