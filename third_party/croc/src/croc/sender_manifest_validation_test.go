package croc

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/linksocks/linktransfer/third_party/croc/src/message"
)

func newManifestValidationClient() *Client {
	return &Client{
		Options: Options{NoPrompt: true, Stdout: true},
		mutex:   &sync.Mutex{},
		stop:    newStop(context.Background()),
	}
}

func assertRejectedSenderManifest(t *testing.T, info SenderInfo, expected string) {
	t.Helper()
	payload, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	client := newManifestValidationClient()
	done, err := client.processMessageFileInfo(message.Message{Bytes: payload})
	if !done || err == nil || !strings.Contains(err.Error(), expected) {
		t.Fatalf("processMessageFileInfo() = (%v, %v), want rejection containing %q", done, err, expected)
	}
	if client.stdoutDir != "" || client.Step2FileInfoTransferred {
		t.Fatalf("receiver prepared output before rejecting manifest: stdoutDir=%q fileInfoTransferred=%v", client.stdoutDir, client.Step2FileInfoTransferred)
	}
}

func TestProcessMessageFileInfoRejectsEmptyManifest(t *testing.T) {
	assertRejectedSenderManifest(t, SenderInfo{}, "manifest is empty")
}

func TestProcessMessageFileInfoRejectsNegativeFileSize(t *testing.T) {
	assertRejectedSenderManifest(t, SenderInfo{
		FilesToTransfer: []FileInfo{{Name: "payload.bin", Size: -1}},
	}, "file size")
}

func TestProcessMessageFileInfoRejectsUnsupportedHashAlgorithm(t *testing.T) {
	assertRejectedSenderManifest(t, SenderInfo{
		FilesToTransfer: []FileInfo{{Name: "payload.bin", Size: 0}},
		HashAlgorithm:   "sha512",
	}, "unsupported hash algorithm")
}

func TestProcessMessageFileInfoRejectsNegativeFolderCount(t *testing.T) {
	assertRejectedSenderManifest(t, SenderInfo{
		EmptyFoldersToTransfer: []FileInfo{{FolderRemote: "empty"}},
		TotalNumberFolders:     -1,
	}, "negative folder count")
}

func TestProcessMessageFileInfoRecomputesFolderCountFromManifest(t *testing.T) {
	client := newManifestValidationClient()
	info := SenderInfo{
		FilesToTransfer:        []FileInfo{{Name: "a.txt", FolderRemote: "project/data", Size: 0}},
		EmptyFoldersToTransfer: []FileInfo{{FolderRemote: "project/empty/sub"}},
		TotalNumberFolders:     2147483647,
		HashAlgorithm:          "xxhash",
	}
	payload, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	done, err := client.processMessageFileInfo(message.Message{Bytes: payload})
	if done || err != nil {
		t.Fatalf("processMessageFileInfo() = (%v, %v)", done, err)
	}
	if client.TotalNumberFolders != 4 {
		t.Fatalf("TotalNumberFolders = %d, want recomputed count 4", client.TotalNumberFolders)
	}
	if err := client.cleanupReceiveFiles(); err != nil {
		t.Fatal(err)
	}
}

func TestProcessMessageFileInfoRejectsTotalSizeOverflow(t *testing.T) {
	const maxInt64 = int64(^uint64(0) >> 1)
	assertRejectedSenderManifest(t, SenderInfo{
		FilesToTransfer: []FileInfo{
			{Name: "first.bin", Size: maxInt64},
			{Name: "second.bin", Size: 1},
		},
	}, "file sizes exceed")
}
