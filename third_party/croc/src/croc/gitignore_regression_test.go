package croc

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetFilesInfoGitIgnoreHierarchy(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	entries := map[string]string{
		".gitignore":                   "data/private.txt\n*.log\ndata/blocked/\n",
		"data/nested/.gitignore":       "!keep.log\nhidden.txt\n",
		"data/private.txt":             "private",
		"data/keep.txt":                "keep",
		"data/nested/hidden.txt":       "hidden",
		"data/nested/keep.log":         "keep",
		"data/nested/skip.log":         "skip",
		"data/blocked/.gitignore":      "!keep.txt\n",
		"data/blocked/keep.txt":        "blocked",
		"data/nested/data/private.txt": "keep",
	}
	for name, content := range entries {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, zipped := range []bool{false, true} {
		t.Run(fmt.Sprint(zipped), func(t *testing.T) {
			files, _, _, err := GetFilesInfo([]string{filepath.Join(root, "data")}, zipped, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			paths := make(map[string]bool)
			for _, f := range files {
				if !zipped {
					paths[filepath.ToSlash(filepath.Join(f.FolderRemote, f.Name))] = true
					continue
				}
				archivePath := filepath.Join(f.FolderSource, f.Name)
				defer os.Remove(archivePath)
				archive, err := zip.OpenReader(archivePath)
				if err != nil {
					t.Fatal(err)
				}
				for _, entry := range archive.File {
					paths[entry.Name] = true
				}
				archive.Close()
			}
			for _, name := range []string{"data/private.txt", "data/nested/hidden.txt", "data/nested/skip.log", "data/blocked/keep.txt"} {
				if paths[name] {
					t.Errorf("ignored file was included: %s", name)
				}
			}
			for _, name := range []string{"data/keep.txt", "data/nested/keep.log", "data/nested/data/private.txt"} {
				if !paths[name] {
					t.Errorf("included file was omitted: %s", name)
				}
			}
		})
	}
	files, _, _, err := GetFilesInfo([]string{filepath.Join(root, "data", "private.txt"), filepath.Join(root, "data", "nested", "keep.log"), filepath.Join(root, "data", "blocked", "keep.txt")}, false, true, nil)
	if err != nil || len(files) != 1 || !strings.HasSuffix(files[0].Name, "keep.log") {
		t.Fatalf("explicit file selection did not honor scoped ignore rules: %v, %v", files, err)
	}
}
