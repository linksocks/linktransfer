package utils

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestCleanupArchiveBackupPreservesUnverifiableDisplacedFile(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := root.Mkdir("backup", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("backup/original", []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := root.Lstat("backup")
	if err != nil {
		t.Fatal(err)
	}
	fileInfo, err := root.Lstat("backup/original")
	if err != nil {
		t.Fatal(err)
	}
	backup := &archiveBackup{
		dir:           "backup",
		dirInfo:       dirInfo,
		displaced:     "backup/original",
		displacedInfo: fileInfo,
	}
	if err := cleanupArchiveBackup(root, backup); err == nil {
		t.Fatal("cleanup removed a rollback file without a content identity")
	}
	data, err := root.ReadFile("backup/original")
	if err != nil || string(data) != "original" {
		t.Fatalf("unverifiable rollback file was removed or changed: %q (%v)", data, err)
	}
}

func TestRollbackArchiveCommitPreservesUnreadableInstalledFile(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := root.WriteFile("installed", []byte("payload"), 0000); err != nil {
		t.Fatal(err)
	}
	info, err := root.Lstat("installed")
	if err != nil {
		t.Fatal(err)
	}
	_, hashErr := HashRootFile(context.Background(), root, "installed", info)
	if !errors.Is(hashErr, os.ErrPermission) {
		if hashErr == nil {
			t.Skip("test process can read mode-000 files")
		}
		t.Fatalf("HashRootFile() error = %v, want permission error", hashErr)
	}
	err = rollbackArchiveCommit(root, []archiveCommitRecord{{
		entryPath:     "installed",
		installed:     info,
		installedHash: []byte("expected"),
	}})
	if err == nil {
		t.Fatal("rollback removed an installed file whose content could not be verified")
	}
	if _, err := root.Lstat("installed"); err != nil {
		t.Fatalf("unverifiable installed file was removed: %v", err)
	}
}

func TestRemoveIncompleteArchiveFileRequiresContentIdentity(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := root.WriteFile("staged", []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := root.Lstat("staged")
	if err != nil {
		t.Fatal(err)
	}
	if err := removeIncompleteArchiveFile(root, "staged", info, nil); err == nil {
		t.Fatal("cleanup removed a staged file without a content identity")
	}
	if _, err := root.Lstat("staged"); err != nil {
		t.Fatalf("staged file without a content identity was removed: %v", err)
	}
}

func TestCopyArchiveFileContentBoundsGrowth(t *testing.T) {
	var destination bytes.Buffer
	hash := sha256.New()
	written, err := copyArchiveFileContent(context.Background(), &destination, strings.NewReader("0123456789"), 3, hash)
	if err == nil {
		t.Fatal("copyArchiveFileContent accepted a source larger than its staged snapshot")
	}
	if written != 4 || destination.String() != "0123" {
		t.Fatalf("copied %d bytes %q, want exactly one byte beyond the 3-byte limit", written, destination.String())
	}
}

func TestCopyArchiveFileContentRequiresExactSize(t *testing.T) {
	var destination bytes.Buffer
	hash := sha256.New()
	written, err := copyArchiveFileContent(context.Background(), &destination, strings.NewReader("abc"), 3, hash)
	if err != nil || written != 3 || destination.String() != "abc" {
		t.Fatalf("copyArchiveFileContent() = %d, %q, %v; want 3, abc, nil", written, destination.String(), err)
	}
}
