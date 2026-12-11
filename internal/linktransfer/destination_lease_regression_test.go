package linktransfer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCurrentBinaryDestinationLeaseCrash(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	ws := startLocalWSRelay(t)
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	source := filepath.Join(t.TempDir(), "project")
	out := t.TempDir()
	mustWriteFile(t, filepath.Join(source, "a.txt"), "first")
	mustWriteFile(t, filepath.Join(source, "z.txt"), "new")
	mustWriteFile(t, filepath.Join(out, "project", "z.txt"), "old")
	common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
	send := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, common...), source), false)
	waitReconnectLog(t, send, "Ready to send", 1)
	recv := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, common...), "--out", out), true)
	waitReconnectLog(t, recv, "Resume '", 1)
	target := filepath.Join(out, "project", "a.txt")
	if data, err := os.ReadFile(target); err != nil || string(data) != "first" {
		t.Fatalf("first transfer checkpoint: %q (%v)", data, err)
	}
	replacement := filepath.Join(t.TempDir(), "a.txt")
	mustWriteFile(t, replacement, "replacement")
	attempt := func(expectConflict bool) {
		t.Helper()
		args := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
		s := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, args...), replacement), false)
		waitReconnectLog(t, s, "Ready to send", 1)
		r := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, args...), "--out", filepath.Join(out, "project"), "--overwrite"), false)
		<-r.done
		<-s.done
		if expectConflict {
			if r.err == nil || s.err == nil || !strings.Contains(r.log.String(), "another transfer") {
				t.Fatalf("active destination was not protected: sender=%v receiver=%v", s.err, r.err)
			}
		} else if r.err != nil || s.err != nil {
			t.Fatalf("abandoned destination was not released: sender=%v receiver=%v", s.err, r.err)
		}
	}
	attempt(true)
	if err := recv.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-recv.done
	_ = send.cmd.Process.Kill()
	<-send.done
	attempt(false)
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "replacement" {
		t.Fatalf("replacement not received: %q (%v)", data, err)
	}
}
