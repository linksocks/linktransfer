package croc

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestSenderInfoWireOmitsLocalSourcePath(t *testing.T) {
	sourcePath := filepath.Join(t.TempDir(), "private", "project", "secret.txt")
	payload, err := json.Marshal(SenderInfo{
		FilesToTransfer: []FileInfo{{
			Name:         "secret.txt",
			FolderRemote: "./",
			FolderSource: sourcePath,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), sourcePath) || strings.Contains(string(payload), `"fs"`) {
		t.Fatalf("sender-local source path was serialized: %s", payload)
	}
	var received SenderInfo
	if err := json.Unmarshal(payload, &received); err != nil {
		t.Fatal(err)
	}
	if got := received.FilesToTransfer[0].FolderSource; got != "" {
		t.Fatalf("receiver populated sender-local source path: %q", got)
	}
}
