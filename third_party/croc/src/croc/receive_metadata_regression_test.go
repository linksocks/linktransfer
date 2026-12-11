package croc

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestIdenticalEmptyFileKeepsExistingPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits are required")
	}
	startPrivateRelay(t, "8501", "8502")
	source := filepath.Join(t.TempDir(), "empty.txt")
	if err := os.WriteFile(source, nil, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	name := filepath.Base(source)
	if err := os.WriteFile(name, nil, 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sender, receiver := newOverwriteGuardPair(t, ctx, "8501", false)
	se, re := sendAndReceive(t, sender, receiver, source)
	if se != nil || re != nil {
		t.Fatalf("send=%v recv=%v", se, re)
	}
	after, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || before.Mode().Perm() != after.Mode().Perm() {
		t.Fatalf("identical empty file was recreated or its permissions changed: before=%o after=%o", before.Mode().Perm(), after.Mode().Perm())
	}
}

func TestExistingFileVerificationKeepsSenderAlive(t *testing.T) {
	startPrivateRelay(t, "8503", "8504")
	source := filepath.Join(t.TempDir(), "existing.txt")
	payload := []byte("existing file")
	if err := os.WriteFile(source, payload, 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	name := filepath.Base(source)
	if err := os.WriteFile(name, payload, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	sender, receiver := newOverwriteGuardPair(t, ctx, "8503", false)
	sender.stop.setIdleTimeout(1500 * time.Millisecond)
	originalHash := receiver.stop.hashRoot
	hashCalled := false
	receiver.stop.hashRoot = func(root *os.Root, filename, algorithm string, progress ...bool) ([]byte, error) {
		hashCalled = true
		select {
		case <-time.After(3500 * time.Millisecond):
		case <-receiver.stop.ctx.Done():
			return nil, receiver.stop.ctx.Err()
		}
		return originalHash(root, filename, algorithm, progress...)
	}
	se, re := sendAndReceive(t, sender, receiver, source)
	data, err := os.ReadFile(name)
	if se != nil || re != nil || err != nil || !bytes.Equal(data, payload) {
		t.Fatalf("slow existing file verification failed: send=%v recv=%v read=%v", se, re, err)
	}
	if !hashCalled {
		t.Fatal("existing-file verification bypassed the context-aware checksum")
	}
}
