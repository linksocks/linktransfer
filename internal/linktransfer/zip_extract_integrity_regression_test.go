package linktransfer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCurrentBinaryExtractedArchiveEntryContentChangedDuringApproval(t *testing.T) {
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
	mustWriteFile(t, filepath.Join(project, "a.txt"), "first ZIP entry")
	mustWriteFile(t, filepath.Join(project, "z.txt"), "new ZIP entry")
	mustWriteFile(t, filepath.Join(out, "project", "z.txt"), "old ZIP entry")
	common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
	send := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, common...), "--zip", project), false)
	waitReconnectLog(t, send, "Ready to send", 1)
	recv := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, common...), "--out", out), true)
	waitReconnectLog(t, recv, "Overwrite 'project/z.txt'", 1)
	stagedFiles, err := filepath.Glob(filepath.Join(out, "project", ".lt-extract-*"))
	if err != nil {
		t.Fatal(err)
	}
	var target string
	for _, stagedFile := range stagedFiles {
		data, readErr := os.ReadFile(stagedFile)
		if readErr == nil && string(data) == "first ZIP entry" {
			target = stagedFile
			break
		}
	}
	if target == "" {
		t.Fatalf("staged archive entry was not found: %v", stagedFiles)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("evil! ZIP entry"), 0600); err != nil {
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
	if send.err == nil || recv.err == nil {
		t.Fatalf("modified extracted archive entry was accepted: sender=%v receiver=%v", send.err, recv.err)
	}
	data, err := os.ReadFile(filepath.Join(out, "project", "a.txt"))
	if err != nil || string(data) != "evil! ZIP entry" {
		t.Fatalf("modified staged archive entry was not preserved: data=%q err=%v", data, err)
	}
}
