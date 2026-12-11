package utils

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func writeRootSourceTestArchive(t *testing.T, path, entry, content string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	entryWriter, err := writer.Create(entry)
	if err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if _, err := entryWriter.Write([]byte(content)); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestUnzipFromRootRejectsReplacedArchiveParentDirectory(t *testing.T) {
	rootPath := t.TempDir()
	staging := filepath.Join(rootPath, "staging")
	replacement := filepath.Join(rootPath, "replacement")
	destination := filepath.Join(rootPath, "extracted")
	if err := os.Mkdir(staging, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(replacement, 0700); err != nil {
		t.Fatal(err)
	}
	writeRootSourceTestArchive(t, filepath.Join(staging, "archive.zip"), "original.txt", "original")
	writeRootSourceTestArchive(t, filepath.Join(replacement, "archive.zip"), "replacement.txt", "replacement")
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	expected, err := root.Lstat(filepath.Join("staging", "archive.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(staging, filepath.Join(rootPath, "saved-staging")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, staging); err != nil {
		t.Fatal(err)
	}
	err = UnzipDirectoryWithPathConflictsAndLimitsFromRoot(
		context.Background(), destination, root, filepath.Join("staging", "archive.zip"), expected,
		io.Discard, false, false, nil, nil, nil, DefaultArchiveExtractionLimits(), nil,
	)
	if err == nil {
		t.Fatal("rooted extraction accepted an archive from a replacement parent directory")
	}
	if _, err := os.Stat(filepath.Join(destination, "replacement.txt")); !os.IsNotExist(err) {
		t.Fatalf("replacement archive was extracted: %v", err)
	}
}

func TestUnzipFromRootDoesNotFollowReplacedArchiveParentSymlink(t *testing.T) {
	rootPath := t.TempDir()
	staging := filepath.Join(rootPath, "staging")
	outside := t.TempDir()
	destination := filepath.Join(rootPath, "extracted")
	if err := os.Mkdir(staging, 0700); err != nil {
		t.Fatal(err)
	}
	writeRootSourceTestArchive(t, filepath.Join(staging, "archive.zip"), "inside.txt", "inside")
	writeRootSourceTestArchive(t, filepath.Join(outside, "archive.zip"), "outside.txt", "outside")
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	expected, err := root.Lstat(filepath.Join("staging", "archive.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(staging, filepath.Join(rootPath, "saved-staging")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, staging); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	err = UnzipDirectoryWithPathConflictsAndLimitsFromRoot(
		context.Background(), destination, root, filepath.Join("staging", "archive.zip"), expected,
		io.Discard, false, false, nil, nil, nil, DefaultArchiveExtractionLimits(), nil,
	)
	if err == nil {
		t.Fatal("rooted extraction followed a replaced archive parent symlink")
	}
	if _, err := os.Stat(filepath.Join(destination, "outside.txt")); !os.IsNotExist(err) {
		t.Fatalf("archive outside the receive root was extracted: %v", err)
	}
}
