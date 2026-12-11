//go:build linux

package utils

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestUnzipDirectoryAllowsSharedOutputRootWithoutTimestampOwnership(t *testing.T) {
	destination := os.TempDir()
	info, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid == uint32(os.Geteuid()) || info.Mode().Perm()&0o002 == 0 {
		t.Skip("temporary directory is not writable by a non-owner")
	}

	base := t.TempDir()
	archivePath := filepath.Join(base, "shared-root.zip")
	archiveFile, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(archiveFile)
	directory := &zip.FileHeader{Name: "./", Method: zip.Store, Modified: time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)}
	directory.SetMode(os.ModeDir | 0o755)
	if _, err := writer.CreateHeader(directory); err != nil {
		t.Fatal(err)
	}
	name := "lt-shared-zip-mtime-" + filepath.Base(filepath.Dir(base)) + "-" + filepath.Base(base) + ".txt"
	file, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(file, "payload"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := archiveFile.Close(); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(destination, name)
	t.Cleanup(func() { _ = os.Remove(target) })
	if err := UnzipDirectoryWithPathConflicts(context.Background(), destination, archivePath, io.Discard, true, false, nil, nil, nil); err != nil {
		t.Fatalf("unzip into writable shared directory failed: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "payload" {
		t.Fatalf("extracted file = %q, %v; want payload", data, err)
	}
}
