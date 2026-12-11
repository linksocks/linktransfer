package linktransfer

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCurrentBinaryApprovalPreview(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, zipped := range []bool{false, true} {
		t.Run(fmt.Sprintf("zip_%v", zipped), func(t *testing.T) {
			wsURL := startLocalWSRelay(t)
			source := filepath.Join(t.TempDir(), "project")
			longName := strings.Repeat("文件", 30) + ".txt"
			payloads := map[string]string{
				"README.md":        "readme",
				"data/sample.csv":  "sample",
				"data/" + longName: "long",
			}
			for i := 0; i < 30; i++ {
				payloads[fmt.Sprintf("extra/file-%02d.txt", i)] = "extra"
			}
			for name, payload := range payloads {
				mustWriteFile(t, filepath.Join(source, filepath.FromSlash(name)), payload)
			}
			mustWriteFile(t, filepath.Join(source, "skip.txt"), "excluded")
			if err := os.Mkdir(filepath.Join(source, "empty"), 0700); err != nil {
				t.Fatal(err)
			}
			out := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			common := []string{"--url", wsURL, "--code", newE2ECode(), "--direct-mode", "relay-only", "--quiet", "--ask"}
			sendArgs := append(append([]string{"send"}, common...), "--exclude", "skip.txt", source)
			if zipped {
				sendArgs = append(sendArgs, "--zip")
			}
			recvArgs := append(append([]string{"recv"}, common...), "--out", out)
			send := exec.CommandContext(ctx, binary, sendArgs...)
			recv := exec.CommandContext(ctx, binary, recvArgs...)
			send.Dir, recv.Dir = t.TempDir(), t.TempDir()
			send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken)
			recv.Env = send.Env
			send.Stdin = strings.NewReader("y\n")
			recv.Stdin = strings.NewReader("y\n")
			var sendOut, sendLog, recvOut, recvLog bytes.Buffer
			send.Stdout, send.Stderr = &sendOut, &sendLog
			recv.Stdout, recv.Stderr = &recvOut, &recvLog
			sd, rd := make(chan error, 1), make(chan error, 1)
			go func() { sd <- send.Run() }()
			time.Sleep(500 * time.Millisecond)
			go func() { rd <- recv.Run() }()
			se, re := <-sd, <-rd
			if se != nil || re != nil {
				t.Fatalf("send=%v recv=%v; sender=%s receiver=%s", se, re, sendLog.String(), recvLog.String())
			}
			for _, log := range []string{sendLog.String(), recvLog.String()} {
				for _, want := range []string{"Transfer: 33 files, 4 folders", "  project/", "    data/\n      sample.csv", "…", "more files"} {
					if !strings.Contains(log, want) {
						t.Errorf("missing %q in preview:\n%s", want, log)
					}
				}
				if !utf8.ValidString(log) || strings.Contains(log, longName) || strings.Contains(log, "skip.txt") {
					t.Errorf("unbounded or excluded name in preview:\n%s", log)
				}
				if strings.Contains(log, "[ZIP]") != zipped || strings.Contains(log, "ZIP: 1 packed archive") != zipped {
					t.Errorf("unexpected ZIP notice:\n%s", log)
				}
				if strings.Count(log, "\n") > 30 {
					t.Errorf("preview too long: %d lines", strings.Count(log, "\n"))
				}
			}
			if sendOut.Len() != 0 || recvOut.Len() != 0 {
				t.Error("confirmation preview leaked into stdout")
			}
			for name, want := range payloads {
				got, err := os.ReadFile(filepath.Join(out, "project", filepath.FromSlash(name)))
				if err != nil || string(got) != want {
					t.Errorf("payload %s: got=%q err=%v", name, got, err)
				}
			}
			if _, err := os.Stat(filepath.Join(out, "project", "skip.txt")); !os.IsNotExist(err) {
				t.Errorf("excluded file present: %v", err)
			}
		})
	}
}
