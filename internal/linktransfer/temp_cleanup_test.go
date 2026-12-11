package linktransfer

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveTempFileIfSamePreservesReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "linktransfer-text-test")
	if err := os.WriteFile(path, []byte("generated"), 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	saved := path + ".saved"
	if err := os.Rename(path, saved); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeTempFileIfSame(path, original); err == nil {
		t.Fatal("cleanup accepted a replacement temporary text file")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "replacement" {
		t.Fatalf("replacement file was removed or changed: %q (%v)", got, err)
	}
	got, err = os.ReadFile(saved)
	if err != nil || string(got) != "generated" {
		t.Fatalf("original temporary text file was lost: %q (%v)", got, err)
	}
}

func TestRemoveTempFileIfSamePreservesSameSnapshotContentModification(t *testing.T) {
	path := filepath.Join(t.TempDir(), "linktransfer-text-test")
	if err := os.WriteFile(path, []byte("generated"), 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	expectedHash := sha256.Sum256([]byte("generated"))
	if err := os.WriteFile(path, []byte("changed!!"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, original.ModTime(), original.ModTime()); err != nil {
		t.Fatal(err)
	}
	modified, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(original, modified) || original.Size() != modified.Size() || original.Mode() != modified.Mode() || !original.ModTime().Equal(modified.ModTime()) {
		t.Fatal("test setup did not preserve the original file snapshot")
	}
	if err := removeTempFileIfSame(path, original, expectedHash[:]); err == nil {
		t.Fatal("cleanup accepted content changed without a snapshot change")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "changed!!" {
		t.Fatalf("modified temporary file was removed or changed: %q (%v)", got, err)
	}
}

func TestRemoveTempFileIfSamePreservesModifiedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "linktransfer-text-test")
	if err := os.WriteFile(path, []byte("generated"), 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("user modified generated text"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeTempFileIfSame(path, original); err == nil {
		t.Fatal("cleanup accepted a modified temporary text file")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "user modified generated text" {
		t.Fatalf("modified temporary file was removed or changed: %q (%v)", got, err)
	}
}
