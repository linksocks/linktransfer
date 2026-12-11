package utils

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveIncompleteArchiveFilePreservesReplacedFile(t *testing.T) {
	rootPath := t.TempDir()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	const name = ".lt-extract-test"
	if err := os.WriteFile(filepath.Join(rootPath, name), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := root.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := HashRootFile(context.Background(), root, name, info)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Rename(name, ".saved-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, name), []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeIncompleteArchiveFile(root, name, info, hash); err == nil {
		t.Fatal("cleanup accepted a replacement at the temporary path")
	}
	got, err := os.ReadFile(filepath.Join(rootPath, name))
	if err != nil || string(got) != "replacement" {
		t.Fatalf("replacement file was removed or changed: %q (%v)", got, err)
	}
}

func TestRemoveIncompleteArchiveFilePreservesSameSnapshotContentChange(t *testing.T) {
	rootPath := t.TempDir()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	const name = ".lt-extract-test"
	if err := os.WriteFile(filepath.Join(rootPath, name), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := root.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := HashRootFile(context.Background(), root, name, info)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, name), []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(rootPath, name), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	current, err := root.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	if !SameFileSnapshot(info, current) {
		t.Fatal("test setup did not preserve the original file snapshot")
	}
	if err := removeIncompleteArchiveFile(root, name, info, hash); err == nil {
		t.Fatal("cleanup accepted content changed without a snapshot change")
	}
	got, err := os.ReadFile(filepath.Join(rootPath, name))
	if err != nil || string(got) != "modified" {
		t.Fatalf("modified file was removed or changed: %q (%v)", got, err)
	}
}

func TestRemoveIncompleteArchiveFileRemovesOwnedFile(t *testing.T) {
	rootPath := t.TempDir()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	const name = ".lt-extract-test"
	if err := os.WriteFile(filepath.Join(rootPath, name), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := root.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := HashRootFile(context.Background(), root, name, info)
	if err != nil {
		t.Fatal(err)
	}
	if err := removeIncompleteArchiveFile(root, name, info, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owned temporary file remains: %v", err)
	}
}

func TestCommitStagedArchiveFilesRejectsReplacedTemporaryFile(t *testing.T) {
	rootPath := t.TempDir()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	const tempPath = ".lt-extract-test"
	if err := os.WriteFile(filepath.Join(rootPath, tempPath), []byte("archive payload"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := root.Lstat(tempPath)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := HashRootFile(context.Background(), root, tempPath, info)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Rename(tempPath, ".saved-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, tempPath), []byte("replacement payload"), 0600); err != nil {
		t.Fatal(err)
	}

	err = commitStagedArchiveFiles(context.Background(), root, []stagedArchiveFile{{
		temp:      &archiveTempFile{path: tempPath, info: info, hash: hash},
		entryPath: "target.txt",
		hash:      hash,
	}}, nil, false, nil, ".")
	if err == nil {
		t.Fatal("commit accepted a replacement at the staged temporary path")
	}
	if _, err := root.Lstat("target.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replacement content was installed at the destination: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(rootPath, tempPath))
	if err != nil || string(got) != "replacement payload" {
		t.Fatalf("replacement temporary file was removed or changed: %q (%v)", got, err)
	}
}
