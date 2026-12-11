package croc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetFilesInfoRejectsFileDirectoryConflict(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(map[bool]string{false: "nonempty", true: "empty"}[empty], func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "data")
			if err := os.WriteFile(file, []byte("regular file"), 0600); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "data")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if !empty {
				if err := os.WriteFile(filepath.Join(dir, "child.txt"), []byte("child"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for _, paths := range [][]string{{file, dir}, {dir, file}} {
				if _, _, _, err := GetFilesInfo(paths, false, false, nil); err == nil || !strings.Contains(err.Error(), "conflicting output path") {
					t.Errorf("GetFilesInfo(%v) error = %v, want conflicting output path", paths, err)
				}
			}
		})
	}
}

func TestSanitizeSenderPathsRejectsFileDirectoryConflict(t *testing.T) {
	for _, tc := range []struct {
		name    string
		files   []FileInfo
		folders []FileInfo
	}{
		{"file_parent", []FileInfo{{Name: "data", FolderRemote: "."}, {Name: "child.txt", FolderRemote: "data/nested"}}, nil},
		{"empty_folder", []FileInfo{{Name: "data", FolderRemote: "."}}, []FileInfo{{FolderRemote: "data"}}},
		{"empty_folder_parent", []FileInfo{{Name: "data", FolderRemote: "."}}, []FileInfo{{FolderRemote: "data/nested"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := sanitizeSenderPaths(tc.files, tc.folders); err == nil || !strings.Contains(err.Error(), "conflicting output path") {
				t.Fatalf("sanitizeSenderPaths() error = %v, want conflicting output path", err)
			}
		})
	}
}

func TestGetFilesInfoRejectsUnmatchedWildcard(t *testing.T) {
	pattern := filepath.Join(t.TempDir(), "*.missing")
	if _, _, _, err := GetFilesInfo([]string{pattern}, false, false, nil); err == nil {
		t.Fatal("unmatched wildcard was silently accepted")
	}
}

func TestGetFilesInfoExcludesEmptyDirectories(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	for _, name := range []string{"keep-empty", "skip-empty"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	files, folders, _, err := GetFilesInfo([]string{root}, false, false, []string{"skip-empty"})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name != "keep.txt" {
		t.Fatalf("files = %+v", files)
	}
	if len(folders) != 1 || filepath.Base(filepath.Clean(folders[0].FolderRemote)) != "keep-empty" {
		t.Fatalf("unexpected empty folders: %+v", folders)
	}
}
