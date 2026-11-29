package utils

import (
	"archive/zip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestZipDirectoryToFileFiltersEntries(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "data")
	if err := os.MkdirAll(filepath.Join(source, "skipdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"keep.txt":           "keep",
		"skip.log":           "skip",
		"skipdir/nested.txt": "skip",
	} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	file, err := os.CreateTemp(base, "data-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	archivePath := file.Name()
	err = ZipDirectoryToFile(file, source, "data", func(pathName string, info os.FileInfo) bool {
		relative, err := filepath.Rel(source, pathName)
		return err == nil && strings.Contains(filepath.ToSlash(relative), "skip")
	})
	if err != nil {
		t.Fatalf("ZipDirectoryToFile() error = %v", err)
	}
	defer os.Remove(archivePath)

	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	names := make(map[string]bool)
	for _, entry := range archive.File {
		names[entry.Name] = true
	}
	if !names["data/keep.txt"] {
		t.Fatal("filtered archive is missing data/keep.txt")
	}
	if names["data/skip.log"] || names["data/skipdir/nested.txt"] {
		t.Fatalf("excluded entries remain in archive: %v", names)
	}
}

func TestValidFileNameRejectsWindowsReservedNames(t *testing.T) {
	for _, name := range []string{"CON", "con.txt", "NUL", "COM1.log", "LPT9", "CON .txt", "trailing."} {
		if err := ValidFileName(name); err == nil {
			t.Errorf("ValidFileName(%q) accepted a Windows-invalid name", name)
		}
	}
}

func TestPathChecksNormalizeWindowsSeparators(t *testing.T) {
	if !HasParentPathComponent(`nested\..\outside`) {
		t.Fatal("HasParentPathComponent() did not recognize Windows-style traversal")
	}
	if !HasPathComponent(`Users\test\.SSH\authorized_keys`, ".ssh") {
		t.Fatal("HasPathComponent() did not recognize a Windows-style SSH path")
	}
}

func TestZipDirectoryExcludesArchiveWhenDestinationIsInsideSource(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "data")
	if err := os.Mkdir(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(source, "archive.zip")
	if err := ZipDirectory(archivePath, source); err != nil {
		t.Fatalf("ZipDirectory() error = %v", err)
	}
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for _, entry := range archive.File {
		if entry.Name == "archive/archive.zip" {
			t.Fatal("archive included itself while being created inside the source directory")
		}
	}
}

func TestZipDirectoryRejectsSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires platform privileges")
	}
	base := t.TempDir()
	source := filepath.Join(base, "data")
	if err := os.Mkdir(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "outside"), filepath.Join(source, "link")); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "data.zip")
	if err := ZipDirectory(archivePath, source); err == nil {
		t.Fatal("ZipDirectory() silently omitted a symbolic link")
	}
	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("failed archive was not removed: %v", err)
	}
}

func TestZipDirectoryRejectsRestrictedSSHPaths(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "data")
	if err := os.MkdirAll(filepath.Join(source, ".SSH"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, ".SSH", "authorized_keys"), []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "data.zip")
	if err := ZipDirectory(archivePath, source); err == nil {
		t.Fatal("ZipDirectory() accepted a restricted SSH directory")
	}
	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("failed archive was not removed: %v", err)
	}
}
