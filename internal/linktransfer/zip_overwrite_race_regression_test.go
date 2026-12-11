package linktransfer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCurrentBinaryExistingArchiveDestinationChangedDuringApproval(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	ws := startLocalWSRelay(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	root := t.TempDir()
	project := filepath.Join(root, "project")
	out := t.TempDir()
	mustWriteFile(t, filepath.Join(project, "a.txt"), "replacement")
	mustWriteFile(t, filepath.Join(project, "z.txt"), "another entry")
	mustWriteFile(t, filepath.Join(out, "project", "a.txt"), "original!!!")
	mustWriteFile(t, filepath.Join(out, "project", "z.txt"), "old entry")
	target := filepath.Join(out, "project", "a.txt")
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
	send := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, common...), "--zip", project), false)
	waitReconnectLog(t, send, "Ready to send", 1)
	recv := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, common...), "--out", out), true)
	waitReconnectLog(t, recv, "Overwrite 'project/a.txt'", 1)
	writer, err := os.OpenFile(target, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteString("tampered!!!"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(target, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("test did not preserve destination snapshot: before=%v after=%v", before, after)
	}
	if _, err := fmt.Fprintln(recv.input, "y"); err != nil {
		t.Fatal(err)
	}
	waitReconnectLog(t, recv, "Overwrite 'project/z.txt'", 1)
	if _, err := fmt.Fprintln(recv.input, "y"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-recv.done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-send.done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if send.err == nil || recv.err == nil {
		t.Fatalf("modified existing destination was overwritten: sender=%v receiver=%v", send.err, recv.err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "tampered!!!" {
		t.Fatalf("concurrent destination data was not preserved: %q (%v)", data, err)
	}
}
