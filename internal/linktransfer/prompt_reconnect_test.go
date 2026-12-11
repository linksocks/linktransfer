package linktransfer

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type reconnectLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *reconnectLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *reconnectLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

type reconnectProcess struct {
	cmd   *exec.Cmd
	log   *reconnectLog
	input io.WriteCloser
	done  chan struct{}
	err   error
}

func startReconnectProcess(t *testing.T, ctx context.Context, binary string, args []string, interactive bool) *reconnectProcess {
	t.Helper()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken, "TMPDIR="+cmd.Dir, "TEMP="+cmd.Dir, "TMP="+cmd.Dir)
	p := &reconnectProcess{cmd: cmd, log: &reconnectLog{}, done: make(chan struct{})}
	cmd.Stderr, cmd.Stdout = p.log, p.log
	if interactive {
		input, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		p.input = input
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		if p.input != nil {
			p.input.Close()
		}
		_ = cmd.Process.Kill()
		<-p.done
		if t.Failed() {
			t.Logf("process %v: %v; log=%s", args[0], p.err, p.log.String())
		}
	})
	return p
}

func waitReconnectLog(t *testing.T, p *reconnectProcess, text string, count int) {
	t.Helper()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if strings.Count(p.log.String(), text) >= count {
			return
		}
		select {
		case <-p.done:
			t.Fatalf("process stopped before %q (%d): %v; log=%s", text, count, p.err, p.log.String())
		case <-timer.C:
			t.Fatalf("missing %q (%d): %s", text, count, p.log.String())
		case <-ticker.C:
		}
	}
}

func TestCurrentBinaryPromptReconnect(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, kind := range []string{"sender_approval", "receiver_approval", "resume", "empty_overwrite", "zip_overwrite"} {
		t.Run(kind, func(t *testing.T) {
			wsURL := startLocalWSRelay(t)
			source := filepath.Join(t.TempDir(), "data")
			out := t.TempDir()
			payload := "payload"
			destination := filepath.Join(out, "data")
			if kind == "zip_overwrite" {
				if err := os.MkdirAll(source, 0700); err != nil {
					t.Fatal(err)
				}
				mustWriteFile(t, filepath.Join(source, "child.txt"), payload)
				destination = filepath.Join(destination, "child.txt")
				mustWriteFile(t, destination, "existing")
			} else {
				if kind == "empty_overwrite" {
					payload = ""
				}
				mustWriteFile(t, source, payload)
				if kind == "resume" || kind == "empty_overwrite" {
					mustWriteFile(t, destination, "existing")
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			common := []string{"--url", wsURL, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			sendArgs := append(append([]string{"send"}, common...), source)
			recvArgs := append(append([]string{"recv"}, common...), "--out", out)
			needle := "Resume '"
			switch kind {
			case "sender_approval":
				sendArgs = append(sendArgs, "--ask")
				needle = "Send to machine"
			case "receiver_approval":
				recvArgs = append(recvArgs, "--ask")
				needle = "Accept from machine"
			case "empty_overwrite":
				needle = "Overwrite '"
			case "zip_overwrite":
				sendArgs = append(sendArgs, "--zip")
				needle = "Overwrite '"
			}
			senderInteractive := kind == "sender_approval"
			send := startReconnectProcess(t, ctx, binary, sendArgs, senderInteractive)
			time.Sleep(500 * time.Millisecond)
			recv := startReconnectProcess(t, ctx, binary, recvArgs, !senderInteractive)
			persistent, peer := recv, send
			restartArgs := sendArgs
			reconnectStatus := "Sender left the transfer."
			if senderInteractive {
				persistent, peer = send, recv
				restartArgs = recvArgs
				reconnectStatus = "Waiting for a new receiver"
			}
			waitReconnectLog(t, persistent, needle, 1)
			// Allow the partner watcher to observe the initial connection.
			time.Sleep(1500 * time.Millisecond)
			if senderInteractive {
				if err := peer.cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
			} else {
				if runtime.GOOS == "windows" {
					t.Skip("sender interruption test requires Unix signals")
				}
				if err := peer.cmd.Process.Signal(os.Interrupt); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-peer.done:
			case <-ctx.Done():
				t.Fatalf("disconnected peer did not exit: %s", peer.log.String())
			}
			waitReconnectLog(t, persistent, reconnectStatus, 1)
			if kind == "resume" || kind == "empty_overwrite" || kind == "zip_overwrite" {
				if got, err := os.ReadFile(destination); err != nil || string(got) != "existing" {
					t.Fatalf("unapproved overwrite: %q (%v)", got, err)
				}
			}
			next := startReconnectProcess(t, ctx, binary, restartArgs, false)
			waitReconnectLog(t, persistent, needle, 2)
			if _, err := fmt.Fprintln(persistent.input, "y"); err != nil {
				t.Fatal(err)
			}
			for _, p := range []*reconnectProcess{persistent, next} {
				select {
				case <-p.done:
					if p.err != nil {
						t.Fatalf("reconnected process failed: %v; log=%s", p.err, p.log.String())
					}
				case <-ctx.Done():
					t.Fatalf("reconnected transfer timed out: %s", p.log.String())
				}
			}
			if got, err := os.ReadFile(destination); err != nil || string(got) != payload {
				t.Fatalf("reconnected payload: got %q want %q (%v)", got, payload, err)
			}
		})
	}
}
