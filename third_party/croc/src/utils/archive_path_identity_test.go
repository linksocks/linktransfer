package utils

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

type replaceZipDestinationWriter struct {
	destination string
	saved       string
	replaced    bool
}

func (w *replaceZipDestinationWriter) Write(p []byte) (int, error) {
	if !w.replaced {
		w.replaced = true
		if err := os.Rename(w.destination, w.saved); err != nil {
			return 0, err
		}
		if err := os.WriteFile(w.destination, []byte("replacement"), 0600); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func TestZipFailureDoesNotRemoveReplacementAtDestinationPath(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "project")
	if err := os.MkdirAll(filepath.Join(source, ".ssh"), 0700); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(base, "archive.zip")
	saved := filepath.Join(base, "original-open-file.zip")
	archive, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	output := &replaceZipDestinationWriter{destination: destination, saved: saved}

	err = ZipDirectoryToFileWithContext(context.Background(), archive, source, "project", nil, output)
	if err == nil {
		t.Fatal("expected restricted source entry to fail archiving")
	}
	data, readErr := os.ReadFile(destination)
	if readErr != nil || string(data) != "replacement" {
		t.Fatalf("replacement destination was removed or modified: %q (%v)", data, readErr)
	}
}

func TestCleanupArchiveBackupPreservesReplacedDirectory(t *testing.T) {
	base := t.TempDir()
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir("backup", 0700); err != nil {
		t.Fatal(err)
	}
	info, err := root.Lstat("backup")
	if err != nil {
		t.Fatal(err)
	}
	backup := &archiveBackup{dir: "backup", dirInfo: info}
	if err := root.Rename("backup", "saved-backup"); err != nil {
		t.Fatal(err)
	}
	if err := root.Mkdir("backup", 0700); err != nil {
		t.Fatal(err)
	}
	if err := cleanupArchiveBackup(root, backup); err == nil {
		t.Fatal("cleanup accepted a replacement backup directory")
	}
	if _, err := root.Stat("backup"); err != nil {
		t.Fatalf("replacement backup directory was removed: %v", err)
	}
	if _, err := root.Stat("saved-backup"); err != nil {
		t.Fatalf("original backup directory was lost: %v", err)
	}
}

func TestCleanupArchiveBackupPreservesReplacedDisplacedFile(t *testing.T) {
	base := t.TempDir()
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir("backup", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("backup/original", []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := root.Lstat("backup")
	if err != nil {
		t.Fatal(err)
	}
	fileInfo, err := root.Lstat("backup/original")
	if err != nil {
		t.Fatal(err)
	}
	backup := &archiveBackup{dir: "backup", dirInfo: dirInfo, displaced: "backup/original", displacedInfo: fileInfo}
	if err := root.Rename("backup/original", "saved-original"); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("backup/original", []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cleanupArchiveBackup(root, backup); err == nil {
		t.Fatal("cleanup accepted a replacement displaced file")
	}
	data, err := root.ReadFile("backup/original")
	if err != nil || string(data) != "replacement" {
		t.Fatalf("replacement displaced file was removed: %q (%v)", data, err)
	}
	if _, err := root.Stat("saved-original"); err != nil {
		t.Fatalf("original displaced file was lost: %v", err)
	}
}
