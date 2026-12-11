package utils

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestZipDoesNotFollowDirectoryReplacedBySymlinkDuringWalk(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "project")
	child := filepath.Join(source, "child")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, "secret.txt"), []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "archive.zip")
	archive, err := os.OpenFile(archivePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(base, "saved-child")
	replaced := false
	shouldSkip := func(path string, info os.FileInfo) bool {
		if !replaced && filepath.Clean(path) == filepath.Clean(child) {
			replaced = true
			if err := os.Rename(child, saved); err != nil {
				t.Fatalf("rename source directory: %v", err)
			}
			if err := os.Symlink(outside, child); err != nil {
				t.Skipf("symlink unavailable: %v", err)
			}
		}
		return false
	}

	zipErr := ZipDirectoryToFileWithContext(context.Background(), archive, source, "project", shouldSkip, io.Discard)
	if !replaced {
		t.Fatal("test did not replace the source directory during traversal")
	}
	if zipErr != nil {
		return
	}
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, file := range reader.File {
		if file.Name != "project/child/secret.txt" {
			continue
		}
		entry, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(entry)
		closeErr := entry.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			t.Fatal(err)
		}
		if string(data) == "outside" {
			t.Fatal("ZIP included a file from outside the source root after a directory was replaced by a symlink")
		}
	}
}
