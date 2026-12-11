package linktransfer

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCurrentBinarySenderApproval(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, kind := range []string{"empty_file", "empty_directory", "regular_file", "mixed"} {
		for _, approved := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s_approved_%v", kind, approved), func(t *testing.T) {
				wsURL := startLocalWSRelay(t)
				source := filepath.Join(t.TempDir(), "data")
				want := map[string]string{}
				switch kind {
				case "empty_directory", "mixed":
					if err := os.Mkdir(source, 0700); err != nil {
						t.Fatal(err)
					}
					if kind == "mixed" {
						want = map[string]string{"data/empty.txt": "", "data/first.txt": "first", "data/second.txt": "second"}
						for name, payload := range want {
							if err := os.WriteFile(filepath.Join(filepath.Dir(source), filepath.FromSlash(name)), []byte(payload), 0600); err != nil {
								t.Fatal(err)
							}
						}
					}
				default:
					payload := ""
					if kind == "regular_file" {
						payload = "payload"
					}
					if err := os.WriteFile(source, []byte(payload), 0600); err != nil {
						t.Fatal(err)
					}
					want["data"] = payload
				}
				out := t.TempDir()
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				args := []string{"--url", wsURL, "--code", newE2ECode(), "--direct-mode", "relay-only", "--quiet"}
				send := exec.CommandContext(ctx, binary, append(append([]string{"send"}, args...), "--ask", source)...)
				recv := exec.CommandContext(ctx, binary, append(append([]string{"recv"}, args...), "--out", out)...)
				send.Dir, recv.Dir = t.TempDir(), t.TempDir()
				send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken)
				recv.Env = send.Env
				answer := "n\n"
				if approved {
					answer = "y\n"
				}
				send.Stdin = strings.NewReader(answer)
				type result struct {
					log []byte
					err error
				}
				sd, rd := make(chan result, 1), make(chan result, 1)
				go func() { b, err := send.CombinedOutput(); sd <- result{b, err} }()
				time.Sleep(500 * time.Millisecond)
				go func() { b, err := recv.CombinedOutput(); rd <- result{b, err} }()
				sr, rr := <-sd, <-rd
				if ctx.Err() != nil || bytes.Count(sr.log, []byte("Send to machine")) != 1 {
					t.Fatalf("sender approval failed: send=%v recv=%v logs=%q %q", sr.err, rr.err, sr.log, rr.log)
				}
				if bytes.Contains(rr.log, []byte("(Y/n)")) {
					t.Errorf("receiver prompted without local --ask: %q", rr.log)
				}
				if !approved {
					if sr.err == nil || rr.err == nil {
						t.Errorf("sender decline not honored: send=%v recv=%v logs=%q %q", sr.err, rr.err, sr.log, rr.log)
					}
					entries, err := os.ReadDir(out)
					if err != nil || len(entries) != 0 {
						t.Errorf("output created before sender consent: %v %v", entries, err)
					}
					return
				}
				if sr.err != nil || rr.err != nil {
					t.Fatalf("approved transfer failed: send=%v recv=%v logs=%q %q", sr.err, rr.err, sr.log, rr.log)
				}
				if kind == "empty_directory" {
					info, err := os.Stat(filepath.Join(out, "data"))
					if err != nil || !info.IsDir() {
						t.Fatalf("empty directory missing: %v", err)
					}
				}
				for name, payload := range want {
					got, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(name)))
					if err != nil || string(got) != payload {
						t.Errorf("%s: got %q, want %q (%v)", name, got, payload, err)
					}
				}
			})
		}
	}
}

type senderPromptLog struct {
	buffer   bytes.Buffer
	prepared chan struct{}
	prompted chan struct{}
}

func (w *senderPromptLog) Write(p []byte) (int, error) {
	n, err := w.buffer.Write(p)
	if bytes.Contains(w.buffer.Bytes(), []byte("Ready to send")) {
		select {
		case <-w.prepared:
		default:
			close(w.prepared)
		}
	}
	if bytes.Contains(w.buffer.Bytes(), []byte("Send to machine")) {
		select {
		case <-w.prompted:
		default:
			close(w.prompted)
		}
	}
	return n, err
}

func (w *senderPromptLog) String() string {
	return w.buffer.String()
}

func TestCurrentBinarySourceChanged(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, kind := range []string{"truncate", "grow", "remove"} {
		t.Run(kind, func(t *testing.T) {
			wsURL := startLocalWSRelay(t)
			source := filepath.Join(t.TempDir(), "payload.bin")
			if err := os.WriteFile(source, bytes.Repeat([]byte("payload"), 10000), 0600); err != nil {
				t.Fatal(err)
			}
			out := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			args := []string{"--url", wsURL, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			send := exec.CommandContext(ctx, binary, append(append([]string{"send"}, args...), "--ask", source)...)
			recv := exec.CommandContext(ctx, binary, append(append([]string{"recv"}, args...), "--out", out)...)
			send.Dir, recv.Dir = t.TempDir(), t.TempDir()
			send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken)
			recv.Env = send.Env
			sendLog := &senderPromptLog{prepared: make(chan struct{}), prompted: make(chan struct{})}
			send.Stderr = sendLog
			input, err := send.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer input.Close()
			if err := send.Start(); err != nil {
				t.Fatal(err)
			}
			sd := make(chan error, 1)
			go func() { sd <- send.Wait() }()
			select {
			case <-sendLog.prepared:
			case err := <-sd:
				t.Fatalf("sender exited before preparing source: %v", err)
			case <-ctx.Done():
				t.Fatal("sender never prepared source")
			}

			var recvLog bytes.Buffer
			recv.Stdout, recv.Stderr = &recvLog, &recvLog
			rd := make(chan error, 1)
			go func() { rd <- recv.Run() }()
			select {
			case <-sendLog.prompted:
			case err := <-sd:
				t.Fatalf("sender exited before confirmation: %v", err)
			case <-ctx.Done():
				t.Fatal("sender confirmation missing")
			}
			switch kind {
			case "truncate":
				err = os.Truncate(source, 0)
			case "grow":
				err = os.Truncate(source, 100000)
			case "remove":
				err = os.Remove(source)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(input, "y\n"); err != nil {
				t.Fatal(err)
			}
			input.Close()
			se, re := <-sd, <-rd
			if ctx.Err() != nil || se == nil || re == nil || !strings.Contains(sendLog.String(), "source file") || !strings.Contains(recvLog.String(), "source file") {
				t.Fatalf("source change not reported: send=%v recv=%v logs=%q %q", se, re, sendLog.String(), recvLog.String())
			}
			entries, err := os.ReadDir(out)
			if err != nil || len(entries) != 0 {
				t.Errorf("changed source wrote output before approval: %v %v", entries, err)
			}
		})
	}
}
