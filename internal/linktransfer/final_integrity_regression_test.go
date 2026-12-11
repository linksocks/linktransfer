package linktransfer

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCurrentBinarySourceContentChangedAfterSelection(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	ws := startLocalWSRelay(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	source := filepath.Join(t.TempDir(), "data")
	out := t.TempDir()
	fixed := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	mustWriteFile(t, source, "old-data")
	if err := os.Chtimes(source, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(out, "data"), "old-data")
	common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
	send := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, common...), source), false)
	waitReconnectLog(t, send, "Ready to send", 1)
	recv := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, common...), "--out", out, "--ask"), true)
	waitReconnectLog(t, recv, "Accept from machine", 1)
	if err := os.WriteFile(source, []byte("new-data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(source, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(recv.input, "y"); err != nil {
		t.Fatal(err)
	}
	<-recv.done
	<-send.done
	sourceData, sourceErr := os.ReadFile(source)
	destinationData, destinationErr := os.ReadFile(filepath.Join(out, "data"))
	if send.err == nil || recv.err == nil {
		t.Fatalf("same-size same-mtime source mutation was accepted: sender=%v receiver=%v source=%q destination=%q", send.err, recv.err, sourceData, destinationData)
	}
	if sourceErr != nil || destinationErr != nil || !bytes.Equal(destinationData, []byte("old-data")) {
		t.Fatalf("existing destination was modified: source=%v destination=%v content=%q", sourceErr, destinationErr, destinationData)
	}
}

func TestCurrentBinaryCompletedFileContentChangedDuringArchiveApproval(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	ws := startLocalWSRelay(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	root := t.TempDir()
	plain := filepath.Join(root, "data.txt")
	project := filepath.Join(root, "project")
	out := t.TempDir()
	mustWriteFile(t, plain, "original")
	mustWriteFile(t, filepath.Join(project, "a.txt"), "first ZIP entry")
	mustWriteFile(t, filepath.Join(project, "z.txt"), "new ZIP entry")
	mustWriteFile(t, filepath.Join(out, "project", "z.txt"), "old ZIP entry")
	common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
	send := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, common...), "--zip", plain, project), false)
	waitReconnectLog(t, send, "Ready to send", 1)
	recv := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, common...), "--out", out), true)
	waitReconnectLog(t, recv, "Overwrite 'project/z.txt'", 1)
	target := filepath.Join(out, "data.txt")
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(target, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(recv.input, "y"); err != nil {
		t.Fatal(err)
	}
	<-recv.done
	<-send.done
	data, err := os.ReadFile(target)
	if send.err == nil || recv.err == nil {
		t.Fatalf("modified completed file was accepted: sender=%v receiver=%v data=%q", send.err, recv.err, data)
	}
	if err != nil || string(data) != "tampered" {
		t.Fatalf("unexpected destination state: data=%q err=%v", data, err)
	}
}
