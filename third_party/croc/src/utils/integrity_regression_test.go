package utils

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCorruptZipPreservesExistingDestination(t *testing.T) {
	base := t.TempDir()
	dst := filepath.Join(base, "out")
	if err := os.Mkdir(dst, 0755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dst, "broken.txt")
	if err := os.WriteFile(old, []byte("valuable original"), 0644); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(base, "broken.zip")
	writeCorruptTestZip(t, archive)
	if err := UnzipDirectory(dst, archive, true); err == nil {
		t.Fatal("accepted corrupt archive")
	}
	data, err := os.ReadFile(old)
	if err != nil || string(data) != "valuable original" {
		t.Fatalf("existing file damaged: %q, %v", data, err)
	}
	entries, err := os.ReadDir(dst)
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary files remain: %v %v", entries, err)
	}
}
