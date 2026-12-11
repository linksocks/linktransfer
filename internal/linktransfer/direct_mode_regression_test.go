package linktransfer

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWaitForDirectDataplane(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		calls := 0
		err := waitForDirectDataplane(context.Background(), func() int { return 1 }, func() string {
			calls++
			if calls >= 2 {
				return "direct"
			}
			return "relay"
		}, time.Second)
		if err != nil || calls < 2 {
			t.Fatalf("direct readiness: calls=%d err=%v", calls, err)
		}
	})
	t.Run("waits for peer before starting timeout", func(t *testing.T) {
		var partners atomic.Int32
		done := make(chan error, 1)
		go func() {
			done <- waitForDirectDataplane(context.Background(), func() int { return int(partners.Load()) }, func() string {
				if partners.Load() > 0 {
					return "direct"
				}
				return "relay"
			}, 40*time.Millisecond)
		}()
		select {
		case err := <-done:
			t.Fatalf("direct readiness timed out before a peer connected: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		partners.Store(1)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("direct connection after peer arrival: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("direct connection did not become ready")
		}
	})
	t.Run("unavailable after peer connects", func(t *testing.T) {
		err := waitForDirectDataplane(context.Background(), func() int { return 1 }, func() string { return "relay" }, 30*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "direct-only: timed out") {
			t.Fatalf("expected direct connection timeout, got %v", err)
		}
	})
	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := waitForDirectDataplane(ctx, func() int { return 0 }, func() string { return "direct" }, time.Second); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	})
}
func TestCurrentBinaryDirectMode(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, tc := range []struct {
		name    string
		enabled bool
	}{
		{"unsupported", false},
		{"available", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.enabled && os.Getenv("LT_TEST_DIRECT") != "1" {
				t.Skip("set LT_TEST_DIRECT=1 to exercise UDP discovery and QUIC connectivity")
			}
			wsURL := startLocalWSRelayWithDirect(t, tc.enabled)
			source := filepath.Join(t.TempDir(), "payload.bin")
			payload := make([]byte, 1<<20)
			if _, err := rand.Read(payload); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(source, payload, 0600); err != nil {
				t.Fatal(err)
			}
			output := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			common := []string{"--code", newE2ECode(), "--url", wsURL, "--direct-mode", "direct-only"}
			send := exec.CommandContext(ctx, binary, append(append([]string{"send"}, common...), source)...)
			recv := exec.CommandContext(ctx, binary, append(append([]string{"recv"}, common...), "--out", output)...)
			send.Dir, recv.Dir = t.TempDir(), t.TempDir()
			send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken)
			recv.Env = send.Env
			type result struct {
				log []byte
				err error
			}
			sd := make(chan result, 1)
			go func() { b, err := send.CombinedOutput(); sd <- result{b, err} }()
			time.Sleep(500 * time.Millisecond)
			rlog, rerr := recv.CombinedOutput()
			if !tc.enabled {
				if ctx.Err() != nil || rerr == nil || !strings.Contains(string(rlog), "direct-only: timed out waiting for a usable direct connection") {
					t.Errorf("expected direct-only failure before process timeout: receiver=%v context=%v log=%s", rerr, ctx.Err(), rlog)
				}
				if _, err := os.Stat(filepath.Join(output, "payload.bin")); !os.IsNotExist(err) {
					t.Errorf("unavailable direct transport created output: %v", err)
				}
				cancel()
				<-sd
				return
			}
			if rerr != nil {
				cancel()
			}
			sr := <-sd
			if sr.err != nil || rerr != nil {
				t.Fatalf("send=%v recv=%v sender=%s receiver=%s", sr.err, rerr, sr.log, rlog)
			}
			got, err := os.ReadFile(filepath.Join(output, "payload.bin"))
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("direct transfer payload mismatch: %v", err)
			}
		})
	}
}
