package croc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWalkSourcePathDoesNotFollowDirectoryReplacedBySymlink(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "project")
	child := filepath.Join(source, "child")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, "secret.txt"), []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	expected, err := os.Lstat(source)
	if err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(base, "saved-child")
	seenOutside := false
	err = walkSourcePath(context.Background(), source, expected, func(pathName string, info, parentInfo os.FileInfo, empty bool) error {
		if filepath.Clean(pathName) == filepath.Clean(child) {
			if err := os.Rename(child, saved); err != nil {
				return err
			}
			if err := os.Symlink(outside, child); err != nil {
				t.Skipf("symlink unavailable: %v", err)
			}
		}
		if filepath.Clean(pathName) == filepath.Join(child, "secret.txt") {
			seenOutside = true
		}
		return nil
	})
	if err == nil {
		t.Fatal("walk accepted a source directory replaced by a symlink")
	}
	if seenOutside {
		t.Fatal("walk visited a file outside the selected source directory")
	}
}
