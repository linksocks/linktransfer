package croc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

func TestRestoreReceivedTempFileRetainsRecoveryCopy(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := root.WriteFile("archive.zip", []byte("original archive"), 0600); err != nil {
		t.Fatal(err)
	}
	expected, err := root.Lstat("archive.zip")
	if err != nil {
		t.Fatal(err)
	}
	const quarantine = ".lt-recovery-test"
	if err := root.Rename("archive.zip", quarantine); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("cleanup verification failed")
	err = restoreReceivedTempFile(root, quarantine, "archive.zip", expected, quarantine, cause)
	if !errors.Is(err, cause) {
		t.Fatalf("restore error = %v, want original cause", err)
	}
	for _, name := range []string{"archive.zip", quarantine} {
		data, readErr := root.ReadFile(name)
		if readErr != nil || string(data) != "original archive" {
			t.Fatalf("recovery copy %s = %q (%v)", name, data, readErr)
		}
	}
	restored, err := root.Lstat("archive.zip")
	if err != nil {
		t.Fatal(err)
	}
	recovery, err := root.Lstat(quarantine)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(restored, recovery) {
		t.Fatal("restored archive and recovery copy do not reference the same file")
	}
}

func TestRestoreReceivedTempFilePreservesQuarantineWhenDestinationExists(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := root.WriteFile("archive.zip", []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(".lt-recovery-test", []byte("original archive"), 0600); err != nil {
		t.Fatal(err)
	}
	expected, err := root.Lstat(".lt-recovery-test")
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("cleanup verification failed")
	err = restoreReceivedTempFile(root, ".lt-recovery-test", "archive.zip", expected, ".lt-recovery-test", cause)
	if !errors.Is(err, cause) {
		t.Fatalf("restore error = %v, want original cause", err)
	}
	replacement, err := root.ReadFile("archive.zip")
	if err != nil || string(replacement) != "replacement" {
		t.Fatalf("replacement destination = %q (%v)", replacement, err)
	}
	original, err := root.ReadFile(".lt-recovery-test")
	if err != nil || string(original) != "original archive" {
		t.Fatalf("quarantined original = %q (%v)", original, err)
	}
}
func TestRemoveReceivedTempFilePreservesReplacedArchive(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	original := []byte("original archive")
	replacement := []byte("user replacement")
	if err := os.WriteFile("archive.zip", original, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat("archive.zip")
	if err != nil {
		t.Fatal(err)
	}
	hash, err := utils.HashFile("archive.zip", "xxhash")
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{
		Options:           Options{HashAlgorithm: "xxhash"},
		FilesToTransfer:   []FileInfo{{Name: "archive.zip", FolderRemote: ".", TempFile: true, Hash: hash}},
		finishedSnapshots: map[int]os.FileInfo{0: info},
		mutex:             &sync.Mutex{},
		stop:              newStop(context.Background()),
	}
	if err := os.Rename("archive.zip", "saved-original.zip"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("archive.zip", replacement, 0600); err != nil {
		t.Fatal(err)
	}
	if err := client.removeReceivedTempFile(0); err == nil {
		t.Fatal("removeReceivedTempFile accepted a replacement archive")
	}
	data, err := os.ReadFile(filepath.Join(root, "archive.zip"))
	if err != nil || string(data) != string(replacement) {
		t.Fatalf("replacement archive was removed or changed: %q (%v)", data, err)
	}
	saved, err := os.ReadFile(filepath.Join(root, "saved-original.zip"))
	if err != nil || string(saved) != string(original) {
		t.Fatalf("original archive was lost: %q (%v)", saved, err)
	}
}
