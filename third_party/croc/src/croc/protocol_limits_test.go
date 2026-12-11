package croc

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/linksocks/linktransfer/third_party/croc/src/message"
)

func TestDecodeRemoteFileRequestRejectsOversizedPayloadBeforeJSONDecode(t *testing.T) {
	payload := bytes.Repeat([]byte{'x'}, maxRemoteFileRequestBytes+1)
	if _, err := decodeRemoteFileRequest(payload); err == nil {
		t.Fatal("decodeRemoteFileRequest accepted an oversized payload")
	}
}

func TestDecodeRemoteFileRequestRejectsExcessiveChunkRanges(t *testing.T) {
	request := RemoteFileRequest{CurrentFileChunkRanges: make([]int64, maxRemoteFileRequestRanges+1)}
	payload, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeRemoteFileRequest(payload); err == nil {
		t.Fatal("decodeRemoteFileRequest accepted too many chunk ranges")
	}
}

func TestDecodeRemoteFileRequestAcceptsBoundedChunkRanges(t *testing.T) {
	request := RemoteFileRequest{CurrentFileChunkRanges: make([]int64, maxRemoteFileRequestRanges)}
	payload, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeRemoteFileRequest(payload); err != nil {
		t.Fatalf("decodeRemoteFileRequest rejected the configured range limit: %v", err)
	}
}

func TestProcessMessageFileInfoRejectsOversizedManifestBeforeJSONDecode(t *testing.T) {
	client := newManifestValidationClient()
	payload := bytes.Repeat([]byte{'x'}, maxSenderManifestBytes+1)
	done, err := client.processMessageFileInfo(message.Message{Bytes: payload})
	if !done || err == nil {
		t.Fatalf("processMessageFileInfo() = (%v, %v), want oversized manifest rejection", done, err)
	}
	if client.stdoutDir != "" || client.Step2FileInfoTransferred {
		t.Fatal("receiver prepared output before rejecting oversized manifest")
	}
}

func TestProcessMessageFileInfoRejectsExcessiveManifestEntries(t *testing.T) {
	folders := make([]FileInfo, maxSenderManifestEntries+1)
	for i := range folders {
		folders[i].FolderRemote = "empty"
	}
	payload, err := json.Marshal(SenderInfo{EmptyFoldersToTransfer: folders})
	if err != nil {
		t.Fatal(err)
	}
	client := newManifestValidationClient()
	done, err := client.processMessageFileInfo(message.Message{Bytes: payload})
	if !done || err == nil {
		t.Fatalf("processMessageFileInfo() = (%v, %v), want manifest entry limit rejection", done, err)
	}
	if client.stdoutDir != "" || client.Step2FileInfoTransferred {
		t.Fatal("receiver prepared output before rejecting excessive manifest entries")
	}
}
