package croc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAbortTransferWithPathErrorDoesNotExposeLocalPathToPeer(t *testing.T) {
	localPath := filepath.Join(t.TempDir(), "private", "source.txt")
	localErr := &os.PathError{Op: "open", Path: localPath, Err: errors.New("permission denied")}
	client, peer := newErrorPrivacyTestClient(t)

	done := make(chan struct{})
	go func() {
		client.abortTransferWithError(localErr)
		close(done)
	}()
	remoteMessage := receiveErrorPrivacyTestMessage(t, peer)
	<-done
	if strings.Contains(remoteMessage.Message, localPath) {
		t.Fatalf("remote error exposed local path %q: %q", localPath, remoteMessage.Message)
	}
	if remoteMessage.Message != "local file operation failed: could not open" {
		t.Fatalf("remote error = %q, want a path-free operation summary", remoteMessage.Message)
	}
	if stored := client.transferError(); stored == nil || !strings.Contains(stored.Error(), localPath) {
		t.Fatalf("local transfer error lost its detailed path: %v", stored)
	}
}

func TestSendErrorDoesNotExposeLocalPathToPeer(t *testing.T) {
	localPath := filepath.Join(t.TempDir(), "private", "source.txt")
	localErr := &os.PathError{Op: "stat", Path: localPath, Err: errors.New("permission denied")}
	client, peer := newErrorPrivacyTestClient(t)
	client.recordTransferError(localErr)

	done := make(chan struct{})
	go func() {
		client.SendError()
		close(done)
	}()
	remoteMessage := receiveErrorPrivacyTestMessage(t, peer)
	<-done
	if strings.Contains(remoteMessage.Message, localPath) {
		t.Fatalf("remote error exposed local path %q: %q", localPath, remoteMessage.Message)
	}
	if remoteMessage.Message != "local file operation failed: could not stat" {
		t.Fatalf("remote error = %q, want a path-free operation summary", remoteMessage.Message)
	}
	if stored := client.transferError(); stored == nil || !strings.Contains(stored.Error(), localPath) {
		t.Fatalf("local transfer error lost its detailed path: %v", stored)
	}
}
