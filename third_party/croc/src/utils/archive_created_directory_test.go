package utils

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRollbackArchiveDirectoriesPreservesReplacedEmptyDirectory(t *testing.T) {
	rootPath := t.TempDir()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	created := []archiveCreatedDirectory{}
	original := make(map[string]archiveDirectorySnapshot)
	if err := mkdirAllArchiveTracked(root, "created/sub", &created, original); err != nil {
		t.Fatal(err)
	}

	originalPath := filepath.Join(rootPath, "created", "sub")
	savedPath := filepath.Join(rootPath, "saved-original")
	if err := os.Rename(originalPath, savedPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(originalPath, 0700); err != nil {
		t.Fatal(err)
	}

	if err := rollbackArchiveDirectories(root, created, original); err == nil {
		t.Fatal("rollback accepted a replacement directory at a path it originally created")
	}
	info, err := os.Stat(originalPath)
	if err != nil {
		t.Fatalf("replacement directory was removed: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("replacement path is not a directory: %v", info.Mode())
	}
	if _, err := os.Stat(savedPath); err != nil {
		t.Fatalf("original directory was lost: %v", err)
	}
}
