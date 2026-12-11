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

type permissionZipEntry struct {
	name    string
	content string
	mode    os.FileMode
}

func writePermissionZip(t *testing.T, archivePath string, entries []permissionZipEntry) {
	t.Helper()
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for _, item := range entries {
		header := &zip.FileHeader{Name: item.name, Method: zip.Store}
		header.SetMode(item.mode)
		entry, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, item.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func requirePermissionDeniedForMode(t *testing.T, mode os.FileMode) {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "permission-probe")
	if err := os.WriteFile(probe, []byte("probe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(probe, mode); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(probe)
	if err == nil {
		file.Close()
		t.Skipf("the current process can read mode-%04o files", mode.Perm())
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Skipf("mode-%04o read returned %v instead of permission denied", mode.Perm(), err)
	}
}
func TestUnzipPreservedUnreadablePermissionsAfterHashVerification(t *testing.T) {
	requirePermissionDeniedForMode(t, 0)
	requirePermissionDeniedForMode(t, 0o004)
	base := t.TempDir()
	t.Chdir(base)
	archivePath := filepath.Join(base, "permissions.zip")
	writePermissionZip(t, archivePath, []permissionZipEntry{
		{name: "locked.txt", content: "locked payload", mode: 0},
		{name: "other-readable-only.txt", content: "other readable payload", mode: 0o004},
		{name: "readable.txt", content: "readable payload", mode: 0o644},
	})

	hashes := make(map[string][]byte)
	err := UnzipDirectoryWithPathConflicts(
		context.Background(),
		"output",
		archivePath,
		io.Discard,
		true,
		true,
		nil,
		[]map[string][]byte{hashes},
		nil,
	)
	if err != nil {
		t.Fatalf("extract archive with mode-000 entry: %v", err)
	}
	info, err := os.Stat(filepath.Join("output", "locked.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0 {
		t.Fatalf("locked.txt permissions = %04o, want 0000", info.Mode().Perm())
	}
	if _, ok := hashes[filepath.Join("output", "locked.txt")]; ok {
		t.Fatal("unreadable entry was added to the post-permission hash manifest")
	}
	otherReadableOnly := filepath.Join("output", "other-readable-only.txt")
	otherInfo, err := os.Stat(otherReadableOnly)
	if err != nil {
		t.Fatal(err)
	}
	if otherInfo.Mode().Perm() != 0o004 {
		t.Fatalf("other-readable-only.txt permissions = %04o, want 0004", otherInfo.Mode().Perm())
	}
	if _, ok := hashes[otherReadableOnly]; ok {
		t.Fatal("file without owner read permission was added to the post-permission hash manifest")
	}
	if _, ok := hashes[filepath.Join("output", "readable.txt")]; !ok {
		t.Fatal("readable entry is missing from the post-permission hash manifest")
	}
	if err := VerifyFileHashes(context.Background(), ".", hashes); err != nil {
		t.Fatalf("verify readable extracted entries: %v", err)
	}
}

func TestUnzipOverwritesExistingUnreadableFile(t *testing.T) {
	requirePermissionDeniedForMode(t, 0)
	base := t.TempDir()
	t.Chdir(base)
	if err := os.Mkdir("output", 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join("output", "locked.txt")
	if err := os.WriteFile(target, []byte("old payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "overwrite.zip")
	writePermissionZip(t, archivePath, []permissionZipEntry{
		{name: "locked.txt", content: "new payload", mode: 0o644},
	})

	if err := UnzipDirectoryWithOptions("output", archivePath, io.Discard, true, false); err != nil {
		t.Fatalf("overwrite unreadable destination: %v", err)
	}
	if err := os.Chmod(target, 0o600); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "new payload" {
		t.Fatalf("overwritten content = %q, want %q", content, "new payload")
	}
}
