package croc

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/linksocks/linktransfer/third_party/croc/src/message"
	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

func TestNewDefaultsArchiveExtractionLimits(t *testing.T) {
	client, err := New(Options{IsSender: true, SharedSecret: "123456"})
	if err != nil {
		t.Fatal(err)
	}
	if client.Options.MaxArchiveFileBytes != utils.DefaultMaxArchiveFileBytes {
		t.Fatalf("MaxArchiveFileBytes = %d, want %d", client.Options.MaxArchiveFileBytes, utils.DefaultMaxArchiveFileBytes)
	}
	if client.Options.MaxArchiveTotalBytes != utils.DefaultMaxArchiveTotalBytes {
		t.Fatalf("MaxArchiveTotalBytes = %d, want %d", client.Options.MaxArchiveTotalBytes, utils.DefaultMaxArchiveTotalBytes)
	}
	if client.Options.MaxArchiveBytes != utils.DefaultMaxArchiveBytes {
		t.Fatalf("MaxArchiveBytes = %d, want %d", client.Options.MaxArchiveBytes, utils.DefaultMaxArchiveBytes)
	}
}

func TestProcessMessageFileInfoRejectsOversizedArchiveBeforePreparingOutput(t *testing.T) {
	client := &Client{
		Options: Options{NoPrompt: true, Stdout: true, MaxArchiveBytes: 1, HashAlgorithm: "xxhash"},
		mutex:   &sync.Mutex{},
		stop:    newStop(context.Background()),
	}
	payload, err := json.Marshal(SenderInfo{
		FilesToTransfer: []FileInfo{{Name: "archive.zip", Size: 2, TempFile: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	done, err := client.processMessageFileInfo(message.Message{Bytes: payload})
	if !done || err == nil || !strings.Contains(err.Error(), "archive exceeds configured compressed size limit") {
		t.Fatalf("processMessageFileInfo() = (%v, %v), want compressed archive size rejection", done, err)
	}
	if client.stdoutDir != "" || client.Step2FileInfoTransferred {
		t.Fatalf("receiver prepared output before rejecting oversized archive: stdoutDir=%q fileInfoTransferred=%v", client.stdoutDir, client.Step2FileInfoTransferred)
	}
}

func TestNewRejectsNegativeArchiveExtractionLimits(t *testing.T) {
	for _, options := range []Options{
		{IsSender: true, SharedSecret: "123456", MaxArchiveBytes: -1},
		{IsSender: true, SharedSecret: "123456", MaxArchiveFileBytes: -1},
	} {
		if _, err := New(options); err == nil {
			t.Errorf("New() accepted negative archive extraction limits: %+v", options)
		}
	}
}

func TestValidateReceiveDestinationsRejectsOversizedArchiveBeforeTransfer(t *testing.T) {
	client := &Client{
		Options:         Options{MaxArchiveBytes: 1},
		FilesToTransfer: []FileInfo{{Name: "archive.zip", Size: 2, TempFile: true}},
	}
	if err := client.validateReceiveDestinations(); err == nil || !strings.Contains(err.Error(), "archive exceeds configured compressed size limit") {
		t.Fatalf("validateReceiveDestinations() error = %v, want compressed archive size rejection", err)
	}
}
