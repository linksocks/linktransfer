package croc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/linksocks/linktransfer/third_party/croc/src/comm"
	"github.com/linksocks/linktransfer/third_party/croc/src/message"
)

var errorPrivacyTestKey = []byte("0123456789abcdef0123456789abcdef")

func newErrorPrivacyTestClient(t *testing.T) (*Client, *comm.Comm) {
	t.Helper()
	localConn, peerConn := net.Pipe()
	client := &Client{
		conn:      make([]*comm.Comm, 1),
		Key:       errorPrivacyTestKey,
		stop:      newStop(context.Background()),
		mutex:     &sync.Mutex{},
		controlMu: &sync.Mutex{},
		Options:   Options{SilenceInstructions: true},
	}
	client.conn[0] = comm.New(localConn)
	peer := comm.New(peerConn)
	t.Cleanup(func() {
		client.stop.Cancel()
		client.closeConnections()
		peer.Close()
	})
	return client, peer
}

func receiveErrorPrivacyTestMessage(t *testing.T, peer *comm.Comm) message.Message {
	t.Helper()
	payload, err := peer.Receive()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := message.Decode(errorPrivacyTestKey, payload)
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestAbortTransferWithErrorDoesNotExposeLocalPathToPeer(t *testing.T) {
	localPath := filepath.Join(t.TempDir(), "private", "project", "secret.txt")
	localErr := fmt.Errorf("validate selected source: %w", &FileOperationError{
		Operation: "inspect source file",
		Path:      localPath,
		Err:       fmt.Errorf("open %s: permission denied", localPath)})
	client, peer := newErrorPrivacyTestClient(t)
	done := make(chan struct{})
	go func() {
		client.abortTransferWithError(localErr)
		close(done)
	}()

	remoteMessage := receiveErrorPrivacyTestMessage(t, peer)
	<-done
	if remoteMessage.Type != message.TypeError {
		t.Fatalf("remote message type = %q, want %q", remoteMessage.Type, message.TypeError)
	}
	if strings.Contains(remoteMessage.Message, localPath) {
		t.Fatalf("remote error exposed local path %q: %q", localPath, remoteMessage.Message)
	}
	if remoteMessage.Message != "local file operation failed: could not inspect source file" {
		t.Fatalf("remote error = %q, want a path-free operation summary", remoteMessage.Message)
	}
	if stored := client.transferError(); stored == nil || !strings.Contains(stored.Error(), localPath) {
		t.Fatalf("local transfer error lost its detailed path: %v", stored)
	}
}

func TestRejectApprovalDoesNotExposeLocalPathToPeer(t *testing.T) {
	localPath := filepath.Join(t.TempDir(), "private", "project", "secret.txt")
	localErr := &FileOperationError{
		Operation: "inspect source file",
		Path:      localPath,
		Err:       fmt.Errorf("open %s: permission denied", localPath)}
	client, peer := newErrorPrivacyTestClient(t)

	done := make(chan error, 1)
	go func() {
		done <- client.rejectApproval(localErr, fmt.Sprintf("local file operation failed: %v", localErr))
	}()

	remoteMessage := receiveErrorPrivacyTestMessage(t, peer)
	if err := <-done; !errors.Is(err, localErr) {
		t.Fatalf("rejectApproval() error = %v, want original local error", err)
	}
	if remoteMessage.Type != message.TypeError {
		t.Fatalf("remote message type = %q, want %q", remoteMessage.Type, message.TypeError)
	}
	if strings.Contains(remoteMessage.Message, localPath) {
		t.Fatalf("approval rejection exposed local path %q: %q", localPath, remoteMessage.Message)
	}
	if remoteMessage.Message != "local file operation failed: could not inspect source file" {
		t.Fatalf("remote error = %q, want a path-free operation summary", remoteMessage.Message)
	}
}
