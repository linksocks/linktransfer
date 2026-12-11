package croc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGitIgnoreHonorsCoreIgnoreCase(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git executable not available for differential testing")
	}
	root := t.TempDir()
	if out, err := exec.Command(git, "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if out, err := exec.Command(git, "-C", root, "config", "core.ignoreCase", "true").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.TXT\n"), 0600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file.txt")
	if err := os.WriteFile(file, []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	want := exec.Command(git, "-C", root, "check-ignore", "-q", "--no-index", "--", "file.txt").Run() == nil
	got, err := collectGitIgnoredPaths(context.Background(), []string{file})
	if err != nil {
		t.Fatal(err)
	}
	if !want || !got[file] {
		t.Fatalf("core.ignoreCase mismatch: Git=%v Linktransfer=%v", want, got[file])
	}
}
