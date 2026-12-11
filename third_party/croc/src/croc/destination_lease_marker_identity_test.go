package croc

import (
	"errors"
	"os"
	"testing"
)

func TestCreateCreatedDirectoryMarkerRejectsReplacementDirectory(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := root.Mkdir("project", 0700); err != nil {
		t.Fatal(err)
	}
	expected, err := root.Lstat("project")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Rename("project", "saved-original"); err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir("project", 0700); err != nil {
		t.Fatal(err)
	}

	_, err = createCreatedDirectoryMarker(root, "project", "0123456789abcdef0123456789abcdef", expected)
	if err == nil {
		t.Fatal("marker creation accepted a replacement destination directory")
	}
	dir, err := root.Open("project")
	if err != nil {
		t.Fatal(err)
	}
	entries, readErr := dir.ReadDir(-1)
	closeErr := dir.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("replacement directory was modified: %v", entries)
	}
}
