package utils

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
)

func TestInstallArchiveFileRejectsSameSnapshotDestinationMutation(t *testing.T) {
	rootPath := t.TempDir()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	target := filepath.Join(rootPath, "existing.txt")
	if err := os.WriteFile(target, []byte("original data"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	expectedHash := sha256.Sum256([]byte("original data"))
	writer, err := os.OpenFile(target, os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteString("tampered data"); err != nil {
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
	if !SameFileSnapshot(before, after) {
		t.Fatalf("test setup changed destination metadata: before=%v after=%v", before, after)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "replacement.tmp"), []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	err = InstallArchiveFile(context.Background(), root, "replacement.tmp", "existing.txt", before, expectedHash[:])
	if err == nil {
		t.Fatal("same-snapshot destination content mutation was overwritten")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "tampered data" {
		t.Fatalf("concurrent destination content was not preserved: %q (%v)", data, err)
	}
	if _, err := root.Stat("replacement.tmp"); err != nil {
		t.Fatalf("replacement temp was unexpectedly removed: %v", err)
	}
}
