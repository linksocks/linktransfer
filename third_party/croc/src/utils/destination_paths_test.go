package utils

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestValidateDestinationPaths(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(dir, "original"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Run("regular_and_missing_paths", func(t *testing.T) {
		if err := ValidateDestinationPaths(context.Background(), root, []string{"original", "new/child"}, []string{"empty"}, true); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("shared_hardlink", func(t *testing.T) {
		if err := os.Link(filepath.Join(dir, "original"), filepath.Join(dir, "alias")); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		if err := ValidateDestinationPaths(context.Background(), root, []string{"alias"}, nil, true); err == nil {
			t.Fatal("in-place write to a shared hard link was allowed")
		}
		if err := ValidateDestinationPaths(context.Background(), root, []string{"alias"}, nil, false); err != nil {
			t.Fatalf("atomic replacement should be allowed: %v", err)
		}
	})
	t.Run("symlink_parent", func(t *testing.T) {
		if err := os.Mkdir(filepath.Join(dir, "actual"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(dir, "actual"), filepath.Join(dir, "linked")); err != nil {
			t.Skipf("symbolic links unavailable: %v", err)
		}
		for _, inPlace := range []bool{true, false} {
			if err := ValidateDestinationPaths(context.Background(), root, []string{"linked/child"}, nil, inPlace); err == nil {
				t.Fatal("linked output directory was allowed")
			}
		}
		if err := ValidateDestinationPaths(context.Background(), root, nil, []string{"linked/nested"}, true); err == nil {
			t.Fatal("empty folder within a linked directory was allowed")
		}
	})
}
