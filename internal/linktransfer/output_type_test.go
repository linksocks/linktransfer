package linktransfer

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCurrentBinaryExistingOutputType(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, kind := range []string{"empty_directory", "named_pipe"} {
		t.Run(kind, func(t *testing.T) {
			wsURL := startLocalWSRelay(t)
			src := filepath.Join(t.TempDir(), "data")
			out := t.TempDir()
			dst := filepath.Join(out, "data")
			if kind == "empty_directory" {
				if err := os.WriteFile(src, nil, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(dst, 0700); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(src, []byte("payload"), 0600); err != nil {
					t.Fatal(err)
				}
				mkfifo, err := exec.LookPath("mkfifo")
				if err != nil {
					t.Skip("mkfifo not available")
				}
				if b, e := exec.Command(mkfifo, dst).CombinedOutput(); e != nil {
					t.Skipf("mkfifo: %v %s", e, b)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			common := []string{"--url", wsURL, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			send := exec.CommandContext(ctx, binary, append(append([]string{"send"}, common...), src)...)
			recv := exec.CommandContext(ctx, binary, append(append([]string{"recv"}, common...), "--out", out, "--overwrite")...)
			send.Dir, recv.Dir = t.TempDir(), t.TempDir()
			send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken)
			recv.Env = send.Env
			type result struct {
				b   []byte
				err error
			}
			sd, rd := make(chan result, 1), make(chan result, 1)
			go func() { b, e := send.CombinedOutput(); sd <- result{b, e} }()
			time.Sleep(500 * time.Millisecond)
			go func() { b, e := recv.CombinedOutput(); rd <- result{b, e} }()
			s, r := <-sd, <-rd
			if ctx.Err() != nil || s.err == nil || r.err == nil || !strings.Contains(string(r.b), "unsupported existing output type") {
				t.Errorf("sender=%v receiver=%v context=%v; logs=%q %q", s.err, r.err, ctx.Err(), s.b, r.b)
			}
			info, err := os.Lstat(dst)
			if err != nil {
				t.Fatal(err)
			}
			if (kind == "empty_directory" && !info.IsDir()) || (kind == "named_pipe" && info.Mode()&os.ModeNamedPipe == 0) {
				t.Fatal("existing output was replaced")
			}
		})
	}
}

func TestSendRejectsEmptySelectionBeforeConnecting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	source := filepath.Join(t.TempDir(), "skip.txt")
	if err := os.WriteFile(source, []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := newSendCmd(ctx)
	cmd.SetArgs([]string{"--url", "ws://127.0.0.1:1", "--exclude", "skip.txt", source})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "no files or directories to send") {
		t.Fatalf("expected empty selection error, got %v", err)
	}
}
