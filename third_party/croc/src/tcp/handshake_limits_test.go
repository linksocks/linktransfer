package tcp

import (
	"context"
	"net"
	"testing"
	"time"
)

func startHandshakeLimitTestServer(t *testing.T, timeout time.Duration, limit int) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunWithOptionsAsync("", "", "test",
			WithCtx(ctx),
			WithHandshakeTimeout(timeout),
			WithMaxConcurrentHandshakes(limit),
			func(s *server) error {
				s.stop.setServer(listener)
				return nil
			},
		)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("TCP server shutdown: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("TCP server did not stop")
		}
	})
	return listener.Addr().String(), cancel, done
}

func TestTCPServerClosesIdleHandshakeAfterTimeout(t *testing.T) {
	address, _, _ := startHandshakeLimitTestServer(t, 100*time.Millisecond, 4)
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	buffer := make([]byte, 1)
	_, err = conn.Read(buffer)
	if err == nil {
		t.Fatal("server kept an incomplete handshake open")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("idle handshake closed after %s, want a bounded timeout", elapsed)
	}
}

func TestTCPServerRejectsHandshakesBeyondConcurrentLimit(t *testing.T) {
	address, _, _ := startHandshakeLimitTestServer(t, 5*time.Second, 1)
	first, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	time.Sleep(50 * time.Millisecond)

	second, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := second.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	_, err = second.Read(make([]byte, 1))
	if err == nil {
		t.Fatal("server kept a connection open beyond the concurrent handshake limit")
	}
}

func TestTCPHandshakeLimitsRejectInvalidOptions(t *testing.T) {
	if err := WithHandshakeTimeout(0)(newDefaultServer()); err == nil {
		t.Fatal("WithHandshakeTimeout accepted zero")
	}
	if err := WithMaxConcurrentHandshakes(0)(newDefaultServer()); err == nil {
		t.Fatal("WithMaxConcurrentHandshakes accepted zero")
	}
	if err := WithMaxConcurrentHandshakes(maxAllowedConcurrentHandshakes + 1)(newDefaultServer()); err == nil {
		t.Fatal("WithMaxConcurrentHandshakes accepted an excessive limit")
	}
}
