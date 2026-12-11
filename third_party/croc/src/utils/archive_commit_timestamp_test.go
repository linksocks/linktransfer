package utils

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCommitStagedArchiveFilesCleansHardlinkedTempAfterTimestampChange(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := root.WriteFile(".lt-extract-temp", []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	tempInfo, err := root.Lstat(".lt-extract-temp")
	if err != nil {
		t.Fatal(err)
	}
	tempHash, err := HashRootFile(context.Background(), root, ".lt-extract-temp", tempInfo)
	if err != nil {
		t.Fatal(err)
	}
	modTime := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := commitStagedArchiveFiles(context.Background(), root, []stagedArchiveFile{{
		temp:      &archiveTempFile{path: ".lt-extract-temp", info: tempInfo},
		entryPath: "target.txt",
		hash:      tempHash,
	}}, map[string]time.Time{"target.txt": modTime}, false, nil, "."); err != nil {
		t.Fatalf("commit failed: %v", err)
	}
	data, err := root.ReadFile("target.txt")
	if err != nil || string(data) != "payload" {
		t.Fatalf("committed file = %q (%v)", data, err)
	}
	info, err := root.Lstat("target.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(modTime) {
		t.Fatalf("committed modification time = %s, want %s", info.ModTime(), modTime)
	}
	if _, err := root.Lstat(".lt-extract-temp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging hard link remains after commit: %v", err)
	}
}
func TestCommitStagedArchiveFilesRollsBackAfterTimestampFailure(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := root.WriteFile(".lt-extract-temp", []byte("new payload"), 0600); err != nil {
		t.Fatal(err)
	}
	tempInfo, err := root.Lstat(".lt-extract-temp")
	if err != nil {
		t.Fatal(err)
	}
	tempHash, err := HashRootFile(context.Background(), root, ".lt-extract-temp", tempInfo)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("target.txt", []byte("original payload"), 0600); err != nil {
		t.Fatal(err)
	}
	existing, err := root.Lstat("target.txt")
	if err != nil {
		t.Fatal(err)
	}
	existingHash, err := HashRootFile(context.Background(), root, "target.txt", existing)
	if err != nil {
		t.Fatal(err)
	}

	modTime := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	err = commitStagedArchiveFiles(context.Background(), root, []stagedArchiveFile{{
		temp:         &archiveTempFile{path: ".lt-extract-temp", info: tempInfo},
		entryPath:    "target.txt",
		existing:     existing,
		existingHash: existingHash,
		hash:         tempHash,
	}}, map[string]time.Time{
		"target.txt":  modTime,
		"missing.txt": modTime,
	}, false, nil, ".")
	if err == nil {
		t.Fatal("commit unexpectedly succeeded when a later timestamp target was missing")
	}
	data, err := root.ReadFile("target.txt")
	if err != nil || string(data) != "original payload" {
		t.Fatalf("original destination was not restored: %q (%v)", data, err)
	}
	entryFile, err := root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	entries, readErr := entryFile.ReadDir(-1)
	if err := errors.Join(readErr, entryFile.Close()); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".lt-extract-backup-") {
			t.Errorf("rollback storage remains after successful restoration: %s", entry.Name())
		}
	}
	currentTemp, err := root.Lstat(".lt-extract-temp")
	if err != nil {
		t.Fatal(err)
	}
	if err := removeIncompleteArchiveFile(root, ".lt-extract-temp", currentTemp, tempHash); err != nil {
		t.Fatal(err)
	}
}
