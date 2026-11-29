package linktransfer

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestCurrentBinaryTransfer(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, threads := range []string{"1", strconv.Itoa(defaultThreads), strconv.Itoa(maxThreads)} {
		t.Run("threads_"+threads, func(t *testing.T) {
			wsURL := startLocalWSRelay(t)
			source := filepath.Join(t.TempDir(), "payload.bin")
			payload := bytes.Repeat([]byte("current-version payload\n"), 10000)
			if err := os.WriteFile(source, payload, 0600); err != nil {
				t.Fatal(err)
			}
			output := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			common := []string{"--code", newE2ECode(), "--url", wsURL, "--threads", threads, "--direct-mode", "relay-only"}
			send := exec.CommandContext(ctx, binary, append(append([]string{"send"}, common...), source)...)
			recv := exec.CommandContext(ctx, binary, append(append([]string{"recv"}, common...), "--out", output)...)
			send.Dir = t.TempDir()
			recv.Dir = t.TempDir()
			send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken)
			recv.Env = send.Env
			type result struct {
				err error
				log []byte
			}
			sendDone, recvDone := make(chan result, 1), make(chan result, 1)
			go func() { b, err := send.CombinedOutput(); sendDone <- result{err, b} }()
			time.Sleep(500 * time.Millisecond)
			go func() { b, err := recv.CombinedOutput(); recvDone <- result{err, b} }()
			sr, rr := <-sendDone, <-recvDone
			if sr.err != nil || rr.err != nil {
				t.Fatalf("send=%v recv=%v\nsender:\n%s\nreceiver:\n%s", sr.err, rr.err, sr.log, rr.log)
			}
			data, err := os.ReadFile(filepath.Join(output, "payload.bin"))
			if err != nil || !bytes.Equal(data, payload) {
				t.Fatalf("payload mismatch: %v", err)
			}
		})
	}
}
