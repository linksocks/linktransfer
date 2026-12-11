package croc

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func replaceTempDirectory(t *testing.T, path string) string {
	t.Helper()
	saved := path + ".saved-original"
	if err := os.Rename(path, saved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "user.txt"), []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	return saved
}

func assertReplacementDirectoryPreserved(t *testing.T, path, saved string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(path, "user.txt"))
	if err != nil || string(data) != "user data" {
		t.Fatalf("replacement directory contents were removed or changed: %q (%v)", data, err)
	}
	if info, err := os.Stat(saved); err != nil || !info.IsDir() {
		t.Fatalf("original staging directory was lost: %v", err)
	}
}

func TestResumeStateClosePreservesReplacedArchiveStagingDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	state := &ResumeState{}
	dir, err := state.archiveStagingDir()
	if err != nil {
		t.Fatal(err)
	}
	saved := replaceTempDirectory(t, dir)
	if err := state.Close(); err == nil {
		t.Fatal("ResumeState.Close accepted a replacement staging directory")
	}
	assertReplacementDirectoryPreserved(t, dir, saved)
}

func TestCleanupReceiveFilesPreservesReplacedStdoutStagingDirectory(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("TEMP", os.Getenv("TMPDIR"))
	t.Setenv("TMP", os.Getenv("TMPDIR"))
	client := &Client{FilesToTransfer: []FileInfo{{Name: "payload"}}, mutex: &sync.Mutex{}}
	if err := client.prepareStdout(); err != nil {
		t.Fatal(err)
	}
	dir := client.stdoutDir
	saved := replaceTempDirectory(t, dir)
	if err := client.cleanupReceiveFiles(); err == nil {
		t.Fatal("cleanupReceiveFiles accepted a replacement stdout staging directory")
	}
	assertReplacementDirectoryPreserved(t, dir, saved)
}

func TestCleanupReceiveFilesPreservesReplacedArchiveStagingDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	client := &Client{
		FilesToTransfer: []FileInfo{{Name: "payload.zip", FolderRemote: "./", TempFile: true}},
		mutex:           &sync.Mutex{},
	}
	if err := client.prepareArchiveStaging(); err != nil {
		t.Fatal(err)
	}
	dir := client.archiveDir
	saved := replaceTempDirectory(t, dir)
	if err := client.cleanupReceiveFiles(); err == nil {
		t.Fatal("cleanupReceiveFiles accepted a replacement archive staging directory")
	}
	assertReplacementDirectoryPreserved(t, dir, saved)
}
