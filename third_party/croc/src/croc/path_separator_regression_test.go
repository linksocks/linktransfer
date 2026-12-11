package croc

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlainSelectionRejectsLiteralBackslash(t *testing.T) {
	if os.PathSeparator != '/' {
		t.Skip("literal backslash requires Unix")
	}
	for _, kind := range []string{"file", "directory", "empty_directory", "root_directory"} {
		t.Run(kind, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "project")
			if kind == "root_directory" {
				root = filepath.Join(filepath.Dir(root), "project\\nested")
			}
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "file":
				if err := os.WriteFile(filepath.Join(root, "a\\b"), []byte("payload"), 0600); err != nil {
					t.Fatal(err)
				}
			case "directory", "empty_directory":
				dir := filepath.Join(root, "a\\b")
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if kind == "directory" {
					if err := os.WriteFile(filepath.Join(dir, "child.txt"), []byte("payload"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			case "root_directory":
				if err := os.WriteFile(filepath.Join(root, "child.txt"), []byte("payload"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, _, _, err := GetFilesInfoWithOutput([]string{root}, false, false, nil, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "backslash") {
				t.Fatalf("expected ambiguous output path error, got %v", err)
			}
		})
	}
}
