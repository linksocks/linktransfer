package utils

import (
	"archive/zip"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeTestZip(t *testing.T, archivePath string, entries map[string]string) {
	t.Helper()
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for name, content := range entries {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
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

func writeSymlinkTestZip(t *testing.T, archivePath string) {
	t.Helper()
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	header := &zip.FileHeader{Name: "link", Method: zip.Store}
	header.SetMode(os.ModeSymlink | 0o777)
	entry, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("../outside")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeCorruptTestZip(t *testing.T, archivePath string) {
	t.Helper()
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	data := []byte("corrupt payload")
	header := &zip.FileHeader{
		Name:               "broken.txt",
		Method:             zip.Store,
		CRC32:              1,
		CompressedSize64:   uint64(len(data)),
		UncompressedSize64: uint64(len(data)),
	}
	entry, err := writer.CreateRaw(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestUnzipDirectoryRejectsSymlinkEntries(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	archivePath := filepath.Join(base, "symlink.zip")
	writeSymlinkTestZip(t, archivePath)
	if err := UnzipDirectory(destination, archivePath, true); err == nil {
		t.Fatal("UnzipDirectory() accepted a symbolic-link entry")
	}
	if _, err := os.Lstat(filepath.Join(destination, "link")); !os.IsNotExist(err) {
		t.Fatalf("symbolic-link entry was extracted: %v", err)
	}
}

func TestUnzipDirectoryRemovesIncompleteFileOnChecksumError(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	archivePath := filepath.Join(base, "corrupt.zip")
	writeCorruptTestZip(t, archivePath)
	if err := UnzipDirectory(destination, archivePath, true); err == nil {
		t.Fatal("UnzipDirectory() accepted an entry with an invalid checksum")
	}
	if _, err := os.Stat(filepath.Join(destination, "broken.txt")); !os.IsNotExist(err) {
		t.Fatalf("incomplete file remains after checksum failure: %v", err)
	}
}

func TestUnzipDirectoryRejectsTraversal(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	if err := os.Mkdir(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "traversal.zip")
	writeTestZip(t, archivePath, map[string]string{"../escaped.txt": "outside"})

	if err := UnzipDirectory(destination, archivePath, true); err == nil {
		t.Fatal("UnzipDirectory() accepted a path traversal entry")
	}
	if _, err := os.Stat(filepath.Join(base, "escaped.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal target exists or could not be checked: %v", err)
	}
}

func TestUnzipDirectoryRejectsInternalParentComponents(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	if err := os.Mkdir(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "internal-traversal.zip")
	writeTestZip(t, archivePath, map[string]string{"nested/../escaped.txt": "outside"})

	if err := UnzipDirectory(destination, archivePath, true); err == nil {
		t.Fatal("UnzipDirectory() accepted an archive path containing a parent component")
	}
	if _, err := os.Stat(filepath.Join(destination, "escaped.txt")); !os.IsNotExist(err) {
		t.Fatalf("normalized traversal target exists or could not be checked: %v", err)
	}
}

func TestUnzipDirectoryRejectsControlCharacters(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	if err := os.Mkdir(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "control.zip")
	writeTestZip(t, archivePath, map[string]string{"bad\nname.txt": "hidden"})
	if err := UnzipDirectory(destination, archivePath, true); err == nil {
		t.Fatal("UnzipDirectory() accepted a filename containing a control character")
	}
	if _, err := os.Stat(filepath.Join(destination, "bad\nname.txt")); !os.IsNotExist(err) {
		t.Fatalf("control-character target exists or could not be checked: %v", err)
	}
}

func TestUnzipDirectoryRejectsSSHDirectory(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	if err := os.Mkdir(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "ssh.zip")
	writeTestZip(t, archivePath, map[string]string{".SSH/authorized_keys": "key"})
	if err := UnzipDirectory(destination, archivePath, true); err == nil {
		t.Fatal("UnzipDirectory() accepted a restricted SSH directory")
	}
	if _, err := os.Stat(filepath.Join(destination, ".SSH", "authorized_keys")); !os.IsNotExist(err) {
		t.Fatalf("restricted SSH target exists or could not be checked: %v", err)
	}
}

func TestUnzipDirectoryRejectsWindowsStyleTraversal(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	if err := os.Mkdir(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "windows-traversal.zip")
	writeTestZip(t, archivePath, map[string]string{`nested\..\escaped.txt`: "outside"})
	if err := UnzipDirectory(destination, archivePath, true); err == nil {
		t.Fatal("UnzipDirectory() accepted Windows-style parent traversal")
	}
	if _, err := os.Stat(filepath.Join(destination, "escaped.txt")); !os.IsNotExist(err) {
		t.Fatalf("Windows traversal target exists or could not be checked: %v", err)
	}
}

func TestUnzipDirectoryAllowsDoubleDotsInFilename(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	if err := os.Mkdir(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "safe.zip")
	writeTestZip(t, archivePath, map[string]string{"release..notes.txt": "safe"})

	if err := UnzipDirectory(destination, archivePath, true); err != nil {
		t.Fatalf("UnzipDirectory() error = %v", err)
	}
	content, err := os.ReadFile(filepath.Join(destination, "release..notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "safe" {
		t.Fatalf("extracted content = %q, want safe", content)
	}
}

func TestUnzipDirectoryHonorsOverwrite(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	if err := os.Mkdir(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destination, "file.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "overwrite.zip")
	writeTestZip(t, archivePath, map[string]string{"file.txt": "new"})

	if err := UnzipDirectory(destination, archivePath, true); err != nil {
		t.Fatalf("UnzipDirectory() error = %v", err)
	}
	content, err := os.ReadFile(filepath.Join(destination, "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "new" {
		t.Fatalf("extracted content = %q, want new", content)
	}
}

func TestUnzipDirectoryKeepsExistingFileWhenOverwriteDeclined(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	if err := os.Mkdir(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(destination, "file.txt")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "decline-overwrite.zip")
	writeTestZip(t, archivePath, map[string]string{"file.txt": "new"})

	originalStdin := os.Stdin
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteString("n\n"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdin = reader
	defer func() {
		os.Stdin = originalStdin
		_ = reader.Close()
	}()

	if err := UnzipDirectory(destination, archivePath, false); err != nil {
		t.Fatalf("UnzipDirectory() error = %v", err)
	}
	content, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "old" {
		t.Fatalf("existing content = %q, want old", content)
	}
}

func TestUnzipDirectoryDoesNotFollowSymlinkOutsideRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires platform privileges")
	}
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(destination, "linked")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	archivePath := filepath.Join(base, "symlink.zip")
	writeTestZip(t, archivePath, map[string]string{"linked/pwned.txt": "outside"})

	if err := UnzipDirectory(destination, archivePath, true); err == nil {
		t.Fatal("UnzipDirectory() followed a symlink outside the destination root")
	}
	if _, err := os.Stat(filepath.Join(outside, "pwned.txt")); !os.IsNotExist(err) {
		t.Fatalf("outside target exists or could not be checked: %v", err)
	}
}
