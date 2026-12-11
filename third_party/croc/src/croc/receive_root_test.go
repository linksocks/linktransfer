package croc

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

func TestReceiveVerificationDoesNotFollowSymlinkParent(t *testing.T) {
	rootPath := t.TempDir()
	outsidePath := t.TempDir()
	payload := []byte("outside payload")
	filename := filepath.Join(outsidePath, "payload.bin")
	if err := os.WriteFile(filename, payload, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsidePath, filepath.Join(rootPath, "outside")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(rootPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })

	hash, err := utils.HashFile(filename, "xxhash")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(filename)
	if err != nil {
		t.Fatal(err)
	}
	file := FileInfo{Name: "payload.bin", FolderRemote: "outside/", Size: info.Size(), Hash: hash}
	client := &Client{
		Options:         Options{HashAlgorithm: "xxhash", AutoResume: true},
		FilesToTransfer: []FileInfo{file},
		mutex:           new(sync.Mutex),
		stop:            newStop(context.Background()),
	}

	if err := client.verifyReceivedFile(filepath.Join(file.FolderRemote, file.Name), file); err == nil {
		t.Fatal("verifyReceivedFile followed a parent symlink outside the receive root")
	}
	if err := client.markFileFinished(0, nil); err == nil {
		t.Fatal("markFileFinished followed a parent symlink outside the receive root")
	}

	client.finishedSnapshots = map[int]os.FileInfo{0: info}
	if err := client.validateFinishedFile(0); err == nil {
		t.Fatal("validateFinishedFile followed a parent symlink outside the receive root")
	}

	state := &ResumeState{}
	state.started(file, info)
	client.Options.ResumeState = state
	if client.autoResumeAllowed(file) {
		t.Fatal("autoResumeAllowed accepted a file outside the receive root")
	}
}
