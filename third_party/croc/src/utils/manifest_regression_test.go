package utils

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestUnzipDirectoryRejectsConflictingManifest(t *testing.T) {
	for _, entries := range [][]string{
		{"data.txt", "data.txt"},
		{"data.txt", "sub/../data.txt"},
		{"data", "data/child.txt"},
		{"data/child.txt", "data"},
		{"data/", "data"},
	} {
		t.Run(entries[0]+"_"+entries[1], func(t *testing.T) {
			dir := t.TempDir()
			archivePath := filepath.Join(dir, "source.zip")
			f, err := os.Create(archivePath)
			if err != nil {
				t.Fatal(err)
			}
			w := zip.NewWriter(f)
			for _, name := range entries {
				entry, err := w.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				if filepath.Base(name) == name || name[len(name)-1] != '/' {
					if _, err := io.WriteString(entry, "data"); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(dir, "output")
			if err := UnzipDirectoryWithOutput(out, archivePath, io.Discard, true); err == nil {
				t.Error("conflicting archive entries were accepted")
			}
			files, err := os.ReadDir(out)
			if err != nil {
				t.Fatal(err)
			}
			if len(files) != 0 {
				t.Errorf("invalid archive wrote output before rejecting the manifest: %v", files)
			}
		})
	}
}
