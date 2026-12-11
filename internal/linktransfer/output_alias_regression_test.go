package linktransfer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func assertNoArchiveStaging(t *testing.T, out string) {
	t.Helper()
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".lt-archive-") {
			t.Fatalf("archive staging directory leaked: %s", entry.Name())
		}
	}
}

func TestCurrentBinaryOutputAliases(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, kind := range []string{"plain_directory_alias", "zip_directory_alias", "plain_hardlink_alias", "plain_external_hardlink"} {
		t.Run(kind, func(t *testing.T) {
			wsURL := startLocalWSRelay(t)
			source := filepath.Join(t.TempDir(), "project")
			out := t.TempDir()
			mustWriteFile(t, filepath.Join(source, "00-before.txt"), "before")
			mustWriteFile(t, filepath.Join(source, "a", "data.txt"), "first independent file")
			mustWriteFile(t, filepath.Join(source, "b", "data.txt"), "second independent file")
			project := filepath.Join(out, "project")
			var protected string
			switch kind {
			case "plain_hardlink_alias", "plain_external_hardlink":
				protected = filepath.Join(project, "a", "data.txt")
				if kind == "plain_external_hardlink" {
					protected = filepath.Join(t.TempDir(), "outside.txt")
				}
				mustWriteFile(t, protected, "existing")
				target := filepath.Join(project, "b", "data.txt")
				if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(protected, target); err != nil {
					t.Skipf("hard links unavailable: %v", err)
				}
			default:
				protected = filepath.Join(project, "shared", "data.txt")
				mustWriteFile(t, protected, "existing")
				for _, dir := range []string{"a", "b"} {
					if err := os.Symlink("shared", filepath.Join(project, dir)); err != nil {
						t.Skipf("symbolic links unavailable: %v", err)
					}
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			common := []string{"--url", wsURL, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			sendArgs := append(append([]string{"send"}, common...), source)
			if kind == "zip_directory_alias" {
				sendArgs = append(sendArgs, "--zip")
			}
			recvArgs := append(append([]string{"recv"}, common...), "--out", out, "--overwrite")
			send := startReconnectProcess(t, ctx, binary, sendArgs, false)
			waitReconnectLog(t, send, "Ready to send", 1)
			recv := startReconnectProcess(t, ctx, binary, recvArgs, false)
			<-send.done
			<-recv.done
			if ctx.Err() != nil || send.err == nil || recv.err == nil {
				t.Errorf("unsafe transfer was not rejected: send=%v recv=%v ctx=%v", send.err, recv.err, ctx.Err())
			}
			if data, err := os.ReadFile(protected); err != nil || string(data) != "existing" {
				t.Errorf("existing file was modified: %q (%v)", data, err)
			}
			if _, err := os.Lstat(filepath.Join(project, "00-before.txt")); !os.IsNotExist(err) {
				t.Errorf("unsafe manifest was not rejected before writing: %v", err)
			}
			assertNoArchiveStaging(t, out)
		})
	}
}

func TestCurrentBinaryZipStaging(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, kind := range []string{"identical_existing_archive", "unrelated_existing_archive"} {
		t.Run(kind, func(t *testing.T) {
			wsURL := startLocalWSRelay(t)
			source := filepath.Join(t.TempDir(), "project")
			mustWriteFile(t, filepath.Join(source, "data.txt"), "payload")
			out := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			common := []string{"--url", wsURL, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			sendArgs := append(append([]string{"send"}, common...), source, "--zip")
			send := startReconnectProcess(t, ctx, binary, sendArgs, false)
			waitReconnectLog(t, send, "Ready to send", 1)
			archives, err := filepath.Glob(filepath.Join(send.cmd.Dir, "project-*.zip"))
			if err != nil || len(archives) != 1 {
				t.Fatalf("generated archives: %v (%v)", archives, err)
			}
			content, err := os.ReadFile(archives[0])
			if err != nil {
				t.Fatal(err)
			}
			if kind == "unrelated_existing_archive" {
				content = []byte("user-owned existing archive")
			}
			oldPath := filepath.Join(out, filepath.Base(archives[0]))
			if err := os.WriteFile(oldPath, content, 0600); err != nil {
				t.Fatal(err)
			}
			recvArgs := append(append([]string{"recv"}, common...), "--out", out)
			if kind == "unrelated_existing_archive" {
				recvArgs = append(recvArgs, "--overwrite")
			}
			recv := startReconnectProcess(t, ctx, binary, recvArgs, false)
			<-send.done
			<-recv.done
			if send.err != nil || recv.err != nil || ctx.Err() != nil {
				t.Fatalf("ZIP transfer failed: send=%v recv=%v ctx=%v", send.err, recv.err, ctx.Err())
			}
			if data, err := os.ReadFile(oldPath); err != nil || !bytes.Equal(data, content) {
				t.Errorf("user-owned archive was changed or removed: %v", err)
			}
			if data, err := os.ReadFile(filepath.Join(out, "project", "data.txt")); err != nil || string(data) != "payload" {
				t.Errorf("extracted file = %q (%v)", data, err)
			}
			assertNoArchiveStaging(t, out)
		})
	}
}
