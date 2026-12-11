package croc

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGetFilesInfoZipPropagatesGitMetadataInspectionError(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("requires Git")
	}
	base := t.TempDir()
	worktree := filepath.Join(base, "worktree")
	gitDir := filepath.Join(base, "metadata")
	if err := os.Mkdir(worktree, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(git, "init", "-q", "--separate-git-dir", gitDir, worktree)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init --separate-git-dir: %v: %s", err, output)
	}
	if err := os.WriteFile(filepath.Join(worktree, "README.md"), []byte("readme"), 0600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(worktree, ".git")
	if err := os.Chmod(marker, 0000); err != nil {
		t.Skipf("filesystem does not support permission testing: %v", err)
	}
	if _, err := os.ReadFile(marker); !errors.Is(err, os.ErrPermission) {
		t.Skip("process can read the protected Git metadata marker")
	}

	outputDir := t.TempDir()
	_, _, _, err = GetFilesInfoWithContext(context.Background(), []string{worktree}, true, false, nil, io.Discard, outputDir)
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("GetFilesInfoWithContext() error = %v, want Git metadata permission error", err)
	}
	entries, readErr := os.ReadDir(outputDir)
	if readErr != nil || len(entries) != 0 {
		t.Fatalf("failed archive selection left generated files: %v (%v)", entries, readErr)
	}
}

func TestRemoveOwnedTempFilePreservesModifiedFileWithoutHash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "generated.zip")
	if err := os.WriteFile(path, []byte("generated"), 0600); err != nil {
		t.Fatal(err)
	}
	expected, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("replacement data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeOwnedTempFile(path, expected, nil, ""); err == nil {
		t.Fatal("cleanup removed a modified temporary file without a content hash")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "replacement data" {
		t.Fatalf("modified temporary file was removed or changed: %q (%v)", data, err)
	}
}

func TestRemoveOwnedTempFileRemovesUnchangedFileWithoutHash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "partial.zip")
	if err := os.WriteFile(path, []byte("partial archive"), 0600); err != nil {
		t.Fatal(err)
	}
	expected, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := removeOwnedTempFile(path, expected, nil, ""); err != nil {
		t.Fatalf("removeOwnedTempFile() error = %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unchanged temporary file remains: %v", err)
	}
}
