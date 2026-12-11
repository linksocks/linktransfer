package linktransfer

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestCurrentBinaryZipOutput(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, tc := range []struct {
		name  string
		quiet bool
	}{
		{"normal", false},
		{"quiet", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wsURL := startLocalWSRelay(t)
			source := filepath.Join(t.TempDir(), "folder")
			mustWriteFile(t, filepath.Join(source, "file.txt"), "hello")
			output := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			common := []string{"--url", wsURL, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			if tc.quiet {
				common = append(common, "--quiet")
			}
			send := exec.CommandContext(ctx, binary, append(append([]string{"send"}, common...), "--zip", source)...)
			recv := exec.CommandContext(ctx, binary, append(append([]string{"recv"}, common...), "--out", output)...)
			send.Dir = t.TempDir()
			recv.Dir = t.TempDir()
			send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken)
			recv.Env = send.Env
			type result struct {
				output []byte
				err    error
			}
			sd, rd := make(chan result, 1), make(chan result, 1)
			go func() { b, err := send.CombinedOutput(); sd <- result{b, err} }()
			time.Sleep(500 * time.Millisecond)
			go func() { b, err := recv.CombinedOutput(); rd <- result{b, err} }()
			sr, rr := <-sd, <-rd
			if sr.err != nil || rr.err != nil {
				t.Fatalf("send=%v recv=%v; sender=%s receiver=%s", sr.err, rr.err, sr.output, rr.output)
			}
			if tc.quiet {
				if !bytes.Contains(sr.output, []byte("Transfer complete.")) || bytes.Contains(sr.output, []byte("Zipping")) {
					t.Fatalf("quiet sender completion/progress output = %q", sr.output)
				}
				if !bytes.Contains(rr.output, []byte("Transfer complete.")) || bytes.Contains(rr.output, []byte("Unzipping file")) {
					t.Fatalf("quiet receiver completion/progress output = %q", rr.output)
				}
			}
			if !tc.quiet && !bytes.Contains(rr.output, []byte("Unzipping file")) {
				t.Fatalf("normal receiver did not print extraction progress: %q", rr.output)
			}
			data, err := os.ReadFile(filepath.Join(output, "folder", "file.txt"))
			if err != nil || string(data) != "hello" {
				t.Fatalf("extracted payload=%q err=%v", data, err)
			}
		})
	}
}
