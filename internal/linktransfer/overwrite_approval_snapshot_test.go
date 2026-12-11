package linktransfer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCurrentBinaryPreservesDestinationChangedDuringOverwriteApproval(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, test := range []struct {
		name     string
		source   string
		original string
		modified string
		prompt   string
	}{
		{name: "same_size_resume", source: "new payload!", original: "old payload!", modified: "user edit!!!", prompt: "Resume 'payload.bin'"},
		{name: "empty_file_overwrite", source: "", original: "old payload!", modified: "user edit!!!", prompt: "Overwrite 'payload.bin'"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ws := startLocalWSRelay(t)
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			source := filepath.Join(t.TempDir(), "payload.bin")
			out := t.TempDir()
			target := filepath.Join(out, "payload.bin")
			mustWriteFile(t, source, test.source)
			mustWriteFile(t, target, test.original)
			fixedTime := time.Unix(1700000000, 0)
			if err := os.Chtimes(target, fixedTime, fixedTime); err != nil {
				t.Fatal(err)
			}
			originalInfo, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}

			common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			send := startReconnectProcess(t, ctx, binary, append([]string{"send"}, append(common, source)...), false)
			waitReconnectLog(t, send, "Ready to send", 1)
			recv := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, common...), "--out", out), true)
			waitReconnectLog(t, recv, test.prompt, 1)

			if err := os.WriteFile(target, []byte(test.modified), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(target, originalInfo.ModTime(), originalInfo.ModTime()); err != nil {
				t.Fatal(err)
			}
			modifiedInfo, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			if !os.SameFile(originalInfo, modifiedInfo) || originalInfo.Size() != modifiedInfo.Size() || !originalInfo.ModTime().Equal(modifiedInfo.ModTime()) {
				t.Fatal("test setup did not preserve the destination file snapshot")
			}

			if _, err := fmt.Fprintln(recv.input, "y"); err != nil {
				t.Fatal(err)
			}
			<-recv.done
			<-send.done
			data, readErr := os.ReadFile(target)
			if readErr != nil || string(data) != test.modified {
				t.Fatalf("destination changed after approval was overwritten: got %q, want %q (read error: %v; send: %v; receive: %v)", data, test.modified, readErr, send.err, recv.err)
			}
			if recv.err == nil {
				t.Fatal("receiver accepted an overwrite after the destination content changed")
			}
		})
	}
}
