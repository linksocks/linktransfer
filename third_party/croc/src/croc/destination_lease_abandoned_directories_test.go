package croc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDestinationLeaseReclaimsAbandonedCreatedDirectories(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	first := &destinationLease{}
	path := filepath.Join("project", "sub", "file.txt")
	if err := first.reserve(context.Background(), []string{path}, nil); err != nil {
		t.Fatal(err)
	}
	if len(first.created) != 2 {
		t.Fatalf("expected two newly created directories, got %d", len(first.created))
	}
	for _, lease := range first.directories {
		if err := lease.file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := first.root.Close(); err != nil {
		t.Fatal(err)
	}
	second := &destinationLease{}
	if err := second.reserve(context.Background(), []string{path}, nil); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"project", filepath.Join("project", "sub")} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Errorf("abandoned destination directory remains: %s (%v)", name, err)
		}
	}
}
func TestDestinationLeaseReclaimsAbandonedDirectoriesWithoutRemovingUserFiles(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	path := filepath.Join("project", "sub", "file.txt")
	first := &destinationLease{}
	if err := first.reserve(context.Background(), []string{path}, nil); err != nil {
		t.Fatal(err)
	}
	for _, lease := range first.directories {
		if err := lease.file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := first.root.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("project", "user.txt"), []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	second := &destinationLease{}
	if err := second.reserve(context.Background(), []string{path}, nil); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join("project", "user.txt")); err != nil || string(data) != "user data" {
		t.Fatalf("user data was removed during abandoned-directory recovery: %q (%v)", data, err)
	}
	if info, err := os.Stat("project"); err != nil || !info.IsDir() {
		t.Fatalf("directory containing user data was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join("project", "sub")); !os.IsNotExist(err) {
		t.Fatalf("abandoned empty child directory remains: %v", err)
	}
}
