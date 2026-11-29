package linktransfer

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/models"
)

func TestResumeRepairsNonzeroCorruption(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	src := filepath.Join(t.TempDir(), "data.bin")
	dst := t.TempDir()
	size := models.TCP_BUFFER_SIZE / 2
	payload := strings.Repeat("A", size) + strings.Repeat("B", size) + strings.Repeat("C", size)
	stale := strings.Repeat("X", size) + string(make([]byte, size)) + strings.Repeat("C", size)
	mustWriteFile(t, src, payload)
	mustWriteFile(t, filepath.Join(dst, "data.bin"), stale)
	old := os.Stdin
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = wr.WriteString("y\n"); err != nil {
		t.Fatal(err)
	}
	wr.Close()
	os.Stdin = rd
	defer func() { os.Stdin = old; rd.Close() }()
	res := runE2ETransfer(t, wsURL, newE2ECode(), []string{"--threads", "1", src}, []string{"--threads", "1", "--out", dst})
	got, err := os.ReadFile(filepath.Join(dst, "data.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if res.sendErr != nil || res.recvErr != nil || !bytes.Equal(got, []byte(payload)) {
		t.Fatalf("send=%v recv=%v identical=%v", res.sendErr, res.recvErr, bytes.Equal(got, []byte(payload)))
	}
}

func TestStdoutPreservesExistingFile(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	src := filepath.Join(t.TempDir(), "data.txt")
	dst := t.TempDir()
	mustWriteFile(t, src, "existing content")
	target := filepath.Join(dst, "data.txt")
	mustWriteFile(t, target, "existing content")
	original := os.Stdout
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = wr
	defer func() { os.Stdout = original; rd.Close(); wr.Close() }()
	output := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(rd); output <- b }()
	res := runE2ETransfer(t, wsURL, newE2ECode(), []string{src}, []string{"--out", dst, "--stdout"})
	wr.Close()
	got := <-output
	data, err := os.ReadFile(target)
	if res.sendErr != nil || res.recvErr != nil || err != nil || string(data) != "existing content" || string(got) != "existing content" {
		t.Fatalf("send=%v recv=%v existing=%q err=%v stdout=%q", res.sendErr, res.recvErr, data, err, got)
	}
}

func TestZipExtractionFailureReachesSender(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	src := filepath.Join(t.TempDir(), "data")
	mustWriteFile(t, filepath.Join(src, "hello.txt"), "payload")
	dst := t.TempDir()
	mustWriteFile(t, filepath.Join(dst, "data"), "original")
	res := runE2ETransfer(t, wsURL, newE2ECode(), []string{"--zip", src}, []string{"--out", dst, "--overwrite"})
	if res.recvErr == nil || res.sendErr == nil {
		t.Fatalf("expected failure on both ends: send=%v recv=%v", res.sendErr, res.recvErr)
	}
	content, err := os.ReadFile(filepath.Join(dst, "data"))
	if err != nil || string(content) != "original" {
		t.Fatalf("original file damaged: %q %v", content, err)
	}
}

func TestRefusedTransferDoesNotReconnect(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	src := filepath.Join(t.TempDir(), "source")
	mustWriteFile(t, src, "payload")
	dst := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(cwd) })
	t.Setenv("LINKSOCKS_TOKEN", e2eTunnelToken)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	original := os.Stdin
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wr.WriteString("n\n"); err != nil {
		t.Fatal(err)
	}
	wr.Close()
	os.Stdin = rd
	defer func() { os.Stdin = original; rd.Close() }()
	common := []string{"--url", wsURL, "--code", newE2ECode(), "--direct-mode", "relay-only", "--threads", "1"}
	send := newSendCmd(ctx)
	send.SetArgs(append(append([]string{}, common...), src))
	recv := newRecvCmd(ctx)
	recv.SetArgs(append(append([]string{}, common...), "--out", dst, "--ask"))
	sendDone, recvDone := make(chan error, 1), make(chan error, 1)
	go func() { sendDone <- send.Execute() }()
	time.Sleep(500 * time.Millisecond)
	go func() { recvDone <- recv.Execute() }()
	var sendErr, recvErr error
	select {
	case sendErr = <-sendDone:
	case <-time.After(7 * time.Second):
		t.Fatal("sender did not stop")
	}
	select {
	case recvErr = <-recvDone:
	case <-time.After(7 * time.Second):
		t.Fatal("receiver did not stop")
	}
	if sendErr == nil || recvErr == nil || !strings.Contains(sendErr.Error(), "refus") || !strings.Contains(recvErr.Error(), "refus") {
		t.Fatalf("expected explicit refusal on both ends; send=%v recv=%v", sendErr, recvErr)
	}
}
