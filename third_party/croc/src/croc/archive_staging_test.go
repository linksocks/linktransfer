package croc

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestArchiveStagingAcrossAttempts(t *testing.T) {
	t.Chdir(t.TempDir())
	state := &ResumeState{}
	t.Cleanup(func() {
		if err := state.Close(); err != nil {
			t.Error(err)
		}
	})
	archive := FileInfo{Name: "project.zip", FolderRemote: ".", TempFile: true, Size: 100, Hash: []byte("first")}
	userFile := archive.Name
	if err := os.WriteFile(userFile, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	prepare := func(file FileInfo) *Client {
		t.Helper()
		client := &Client{
			mutex:           &sync.Mutex{},
			Options:         Options{ResumeState: state, AutoResume: true},
			FilesToTransfer: []FileInfo{file},
		}
		if err := client.prepareArchiveStaging(); err != nil {
			t.Fatal(err)
		}
		return client
	}
	first := prepare(archive)
	staged := first.FilesToTransfer[0]
	filename := filepath.Join(staged.FolderRemote, staged.Name)
	if filename == userFile {
		t.Fatal("archive is not isolated from user files")
	}
	if err := os.MkdirAll(staged.FolderRemote, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(filename)
	if err != nil {
		t.Fatal(err)
	}
	state.started(staged, info)
	if err := first.cleanupReceiveFiles(); err != nil {
		t.Fatal(err)
	}
	retry := prepare(archive)
	if retry.FilesToTransfer[0].FolderRemote != staged.FolderRemote || !retry.autoResumeAllowed(retry.FilesToTransfer[0]) {
		t.Fatal("archive resume identity was lost after disconnect")
	}
	if data, err := os.ReadFile(filename); err != nil || string(data) != "partial" {
		t.Fatalf("partial archive was not retained: %q (%v)", data, err)
	}
	changed := archive
	changed.Hash = []byte("different")
	replacement := prepare(changed)
	if replacement.FilesToTransfer[0].FolderRemote == staged.FolderRemote || replacement.autoResumeAllowed(replacement.FilesToTransfer[0]) {
		t.Fatal("a changed archive inherited another archive's partial payload")
	}
	dir := state.archiveDir
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("archive staging was not removed: %v", err)
	}
	if data, err := os.ReadFile(userFile); err != nil || string(data) != "existing" {
		t.Fatalf("user file was changed: %q (%v)", data, err)
	}
}

func TestArchiveStagingWithoutResumeState(t *testing.T) {
	t.Chdir(t.TempDir())
	client := &Client{
		FilesToTransfer: []FileInfo{{Name: "project.zip", FolderRemote: ".", TempFile: true}},
		mutex:           &sync.Mutex{},
	}
	if err := client.prepareArchiveStaging(); err != nil {
		t.Fatal(err)
	}
	dir := client.archiveDir
	if dir == "" {
		t.Fatal("client did not own its staging directory")
	}
	if err := client.cleanupReceiveFiles(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("archive staging was not removed: %v", err)
	}
}
