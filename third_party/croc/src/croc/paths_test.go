package croc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureEmptyFolderPreservesExistingContents(t *testing.T) {
	base := t.TempDir()
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.MkdirAll("empty", 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, "empty", "old.txt")
	if err := os.WriteFile(file, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"empty", ".", "new"} {
		if err := ensureEmptyFolder(root, folder); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(file)
	if err != nil || string(got) != "old" {
		t.Fatalf("existing content = %q, error = %v", got, err)
	}
	if info, err := root.Stat("new"); err != nil || !info.IsDir() {
		t.Fatalf("new directory not created: %v", err)
	}
}

func TestEnsureEmptyFolderRejectsFileConflict(t *testing.T) {
	base := t.TempDir()
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	file := filepath.Join(base, "existing")
	if err := os.WriteFile(file, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureEmptyFolder(root, "existing"); err == nil {
		t.Fatal("file conflict was not reported")
	}
	got, err := os.ReadFile(file)
	if err != nil || string(got) != "keep" {
		t.Fatalf("existing file = %q, error = %v", got, err)
	}
}

func TestSanitizeSenderPathsRejectsEmptyFolderTraversal(t *testing.T) {
	err := sanitizeSenderPaths(nil, []FileInfo{{FolderRemote: "../../outside"}})
	if err == nil || !strings.Contains(err.Error(), "empty folder path") {
		t.Fatalf("sanitizeSenderPaths() error = %v, want an empty-folder path error", err)
	}
}

func TestSanitizeSenderPathsRejectsInternalParentComponents(t *testing.T) {
	err := sanitizeSenderPaths(nil, []FileInfo{{FolderRemote: "nested/../outside"}})
	if err == nil {
		t.Fatal("sanitizeSenderPaths() accepted an empty-folder path with a parent component")
	}
}

func TestSanitizeSenderPathsRejectsWindowsStyleTraversal(t *testing.T) {
	err := sanitizeSenderPaths(nil, []FileInfo{{FolderRemote: `nested\..\outside`}})
	if err == nil {
		t.Fatal("sanitizeSenderPaths() accepted Windows-style parent traversal")
	}
}

func TestSanitizeSenderPathsRejectsWindowsStylePathInFilename(t *testing.T) {
	err := sanitizeSenderPaths([]FileInfo{{FolderRemote: ".", Name: `nested\..\outside.txt`}}, nil)
	if err == nil {
		t.Fatal("sanitizeSenderPaths() accepted a Windows-style path in a filename")
	}
}

func TestSanitizeSenderPathsRejectsWindowsReservedFilename(t *testing.T) {
	err := sanitizeSenderPaths([]FileInfo{{FolderRemote: ".", Name: "CON.txt"}}, nil)
	if err == nil {
		t.Fatal("sanitizeSenderPaths() accepted a Windows reserved filename")
	}
}

func TestSanitizeSenderPathsRejectsAbsoluteEmptyFolder(t *testing.T) {
	err := sanitizeSenderPaths(nil, []FileInfo{{FolderRemote: "/tmp/outside"}})
	if err == nil {
		t.Fatal("sanitizeSenderPaths() accepted an absolute empty-folder path")
	}
}

func TestSanitizeSenderPathsRejectsTraversalInFileName(t *testing.T) {
	err := sanitizeSenderPaths([]FileInfo{{FolderRemote: "nested", Name: "../outside.txt"}}, nil)
	if err == nil {
		t.Fatal("sanitizeSenderPaths() accepted a filename containing path traversal")
	}
}

func TestSanitizeSenderPathsRejectsSSHFolderCaseInsensitively(t *testing.T) {
	err := sanitizeSenderPaths(nil, []FileInfo{{FolderRemote: "Users/test/.SSH"}})
	if err == nil {
		t.Fatal("sanitizeSenderPaths() accepted an SSH folder path")
	}
}

func TestSanitizeSenderPathsCleansLocalPaths(t *testing.T) {
	files := []FileInfo{{FolderRemote: "./nested/./files/", Name: "data.txt"}}
	emptyFolders := []FileInfo{{FolderRemote: "./empty/"}}
	if err := sanitizeSenderPaths(files, emptyFolders); err != nil {
		t.Fatalf("sanitizeSenderPaths() error = %v", err)
	}
	if files[0].FolderRemote != filepath.Join("nested", "files") {
		t.Fatalf("file folder = %q, want files", files[0].FolderRemote)
	}
	if emptyFolders[0].FolderRemote != "empty" {
		t.Fatalf("empty folder = %q, want empty", emptyFolders[0].FolderRemote)
	}
}
