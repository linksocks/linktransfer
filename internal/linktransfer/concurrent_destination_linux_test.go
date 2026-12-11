package linktransfer

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCurrentBinaryConcurrentDestination(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	ws := startLocalWSRelay(t)
	ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
	defer cancel()
	first := filepath.Join(t.TempDir(), "project")
	second := filepath.Join(t.TempDir(), "project")
	out := t.TempDir()
	mustWriteFile(t, filepath.Join(first, "data.bin"), "AAAA")
	if err := os.Truncate(filepath.Join(first, "data.bin"), 128<<20); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(second, "data.bin"), "BBBB")
	commonA := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
	commonB := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
	sendA := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, commonA...), "--zip", first), false)
	waitReconnectLog(t, sendA, "Ready to send", 1)
	sendB := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, commonB...), second), false)
	waitReconnectLog(t, sendB, "Ready to send", 1)
	recvA := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, commonA...), "--out", out), false)
	target := filepath.Join(out, "project", "data.bin")
	paused := false
	defer func() {
		if paused {
			_ = recvA.cmd.Process.Signal(syscall.SIGCONT)
		}
	}()
	timer := time.NewTimer(40 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for !paused {
		select {
		case <-recvA.done:
			t.Fatalf("first receiver finished before extraction checkpoint: %v", recvA.err)
		case <-timer.C:
			t.Fatal("no extraction temp file observed")
		case <-tick.C:
			entries, _ := filepath.Glob(filepath.Join(out, "project", ".lt-extract-*"))
			if len(entries) > 0 {
				if err := recvA.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
					t.Fatal(err)
				}
				paused = true
			}
		}
	}
	time.Sleep(40 * time.Millisecond)
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("did not pause before commit: %v", err)
	}
	recvB := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, commonB...), "--out", out), false)
	select {
	case <-recvB.done:
	case <-time.After(8 * time.Second):
		t.Fatal("second transfer did not complete")
	}
	<-sendB.done
	if recvB.err == nil || sendB.err == nil || !strings.Contains(recvB.log.String(), "another transfer") {
		t.Errorf("conflicting transfer not rejected: sender=%v receiver=%v", sendB.err, recvB.err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("conflicting receiver wrote destination: %v", err)
	}
	if err := recvA.cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	paused = false
	<-recvA.done
	<-sendA.done
	if recvA.err != nil || sendA.err != nil {
		t.Fatalf("first transfer failed: recv=%v send=%v", recvA.err, sendA.err)
	}
	file, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() != 128<<20 {
		t.Fatalf("wrong output size: %v (%v)", info, err)
	}
	var head [4]byte
	if _, err := io.ReadFull(file, head[:]); err != nil || string(head[:]) != "AAAA" {
		t.Fatalf("destination was overwritten: %q (%v)", head, err)
	}
}

func TestCurrentBinaryZipCancellation(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	source := filepath.Join(t.TempDir(), "project")
	mustWriteFile(t, filepath.Join(source, "a-large.bin"), "payload")
	if err := os.Truncate(filepath.Join(source, "a-large.bin"), 256<<20); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(source, "z-after.txt"), "after interrupt")
	send := startReconnectProcess(t, ctx, binary, []string{"send", "--zip", "--url", "ws://127.0.0.1:1", "--direct-mode", "relay-only", source}, false)
	timer := time.NewTimer(6 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	started := false
	for !started {
		select {
		case <-send.done:
			t.Fatalf("sender exited before cancellation: %v", send.err)
		case <-timer.C:
			t.Fatal("archive creation was not observed")
		case <-tick.C:
			archives, _ := filepath.Glob(filepath.Join(send.cmd.Dir, "project-*.zip"))
			if len(archives) == 1 {
				if info, err := os.Stat(archives[0]); err == nil && info.Size() >= 1<<20 {
					started = true
				}
			}
		}
	}
	if err := send.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case <-send.done:
	case <-time.After(3 * time.Second):
		t.Fatal("sender did not stop promptly")
	}
	archives, err := filepath.Glob(filepath.Join(send.cmd.Dir, "project-*.zip"))
	if err != nil || len(archives) != 0 || strings.Contains(send.log.String(), "Adding project/z-after.txt") {
		t.Fatalf("canceled archive was not stopped and removed: %v (%v)", archives, err)
	}
}
