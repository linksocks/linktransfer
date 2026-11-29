package linktransfer

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/tcp"
)

func TestValidateThreadCount(t *testing.T) {
	for _, threads := range []int{1, defaultThreads, maxThreads} {
		if err := validateThreadCount(threads); err != nil {
			t.Errorf("validateThreadCount(%d) error = %v", threads, err)
		}
	}
	for _, threads := range []int{0, -1, maxThreads + 1} {
		if err := validateThreadCount(threads); err == nil {
			t.Errorf("validateThreadCount(%d) should reject the value", threads)
		}
	}
}

func TestRelayPortBlocksDoNotOverlap(t *testing.T) {
	for _, threads := range []int{1, 4, 8} {
		t.Run(strconv.Itoa(threads), func(t *testing.T) {
			blockWidth := threads + 1
			seen := make(map[int]string)
			for i := 0; i < 10000; i++ {
				code := "relay-port-code-" + strconv.Itoa(i)
				base := relayBasePortFromCode(code, threads)
				for offset := 1; offset < blockWidth; offset++ {
					if other, ok := seen[base-offset]; ok {
						t.Fatalf("port blocks for %q and %q overlap at %d", code, other, base)
					}
					if other, ok := seen[base+offset]; ok {
						t.Fatalf("port blocks for %q and %q overlap at %d", code, other, base+offset)
					}
				}
				seen[base] = code

				ports := relayPortsFromCode(code, threads)
				if len(ports) != blockWidth {
					t.Fatalf("relay port count = %d, want %d", len(ports), blockWidth)
				}
				lastPort, err := strconv.Atoi(ports[len(ports)-1])
				if err != nil {
					t.Fatalf("invalid last relay port %q: %v", ports[len(ports)-1], err)
				}
				if lastPort > relayPortMax {
					t.Fatalf("relay port block ends at %d, above %d", lastPort, relayPortMax)
				}
			}
		})
	}
}

func findFreePortBlock(t *testing.T, count int) int {
	t.Helper()
	for base := relayPortMin; base < relayPortMin+1000; base++ {
		listeners := make([]net.Listener, 0, count)
		available := true
		for offset := 0; offset < count; offset++ {
			address := net.JoinHostPort("127.0.0.1", strconv.Itoa(base+offset))
			listener, err := net.Listen("tcp4", address)
			if err != nil {
				available = false
				break
			}
			listeners = append(listeners, listener)
		}
		for _, listener := range listeners {
			_ = listener.Close()
		}
		if available {
			return base
		}
	}
	t.Skip("no consecutive free test ports")
	return 0
}

func TestSetupLocalRelayWaitsForEveryPort(t *testing.T) {
	const threads = 2
	basePort := findFreePortBlock(t, threads+1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	relay, err := setupLocalRelay(ctx, basePort, threads, "test")
	if err != nil {
		t.Fatalf("setupLocalRelay() error = %v", err)
	}
	if len(relay.ports) != threads+1 {
		relay.close()
		t.Fatalf("relay ports = %d, want %d", len(relay.ports), threads+1)
	}
	for _, port := range relay.ports {
		if err := tcp.PingServer(net.JoinHostPort("127.0.0.1", port)); err != nil {
			relay.close()
			t.Errorf("relay port %s did not respond to ping: %v", port, err)
		}
	}
	relay.close()

	for _, port := range relay.ports {
		address := net.JoinHostPort("127.0.0.1", port)
		listener, err := net.Listen("tcp4", address)
		if err != nil {
			t.Errorf("relay port %s was not released: %v", port, err)
			continue
		}
		_ = listener.Close()
	}
}

func TestLocalRelayFailureCancelsRuntime(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	relay := &localRelayRuntime{
		ctx:    ctx,
		cancel: cancel,
		failed: make(chan struct{}),
	}
	expected := errors.New("listener failed")
	relay.fail(expected)
	select {
	case <-relay.failed:
	case <-time.After(time.Second):
		t.Fatal("relay failure was not published")
	}
	if !errors.Is(relay.failureError(), expected) {
		t.Fatalf("relay failure = %v, want %v", relay.failureError(), expected)
	}
	if !errors.Is(relay.ctx.Err(), context.Canceled) {
		t.Fatalf("relay context error = %v, want cancellation", relay.ctx.Err())
	}
	relay.close()
}

func TestSetupLocalRelayReportsOccupiedPort(t *testing.T) {
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := occupied.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rt, err := setupLocalRelay(ctx, port, 1, "test")
	if rt != nil {
		rt.close()
		t.Fatal("setupLocalRelay unexpectedly succeeded")
	}
	if err == nil || !strings.Contains(err.Error(), strconv.Itoa(port)) {
		t.Fatalf("setupLocalRelay error = %v, want occupied port %d", err, port)
	}
}

func TestSetupLocalRelayReleasesAllPortsOnFailure(t *testing.T) {
	for port := relayPortMin; port < relayPortMin+200; port += 2 {
		firstAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		first, err := net.Listen("tcp4", firstAddr)
		if err != nil {
			continue
		}
		second, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port+1)))
		_ = first.Close()
		if err != nil {
			continue
		}
		defer second.Close()
		if rt, err := setupLocalRelay(context.Background(), port, 1, "test"); err == nil {
			rt.close()
			t.Fatal("setupLocalRelay unexpectedly succeeded")
		}
		first, err = net.Listen("tcp4", firstAddr)
		if err != nil {
			t.Fatalf("partially reserved port was not released: %v", err)
		}
		_ = first.Close()
		return
	}
	t.Skip("no consecutive free test ports")
}

func TestReceiverAllowsOnlyCurrentRelayPorts(t *testing.T) {
	for _, threads := range []int{1, defaultThreads, maxThreads} {
		ac, err := relayReceiverAccessControl("current-test-code", threads)
		if err != nil {
			t.Fatal(err)
		}
		base := relayBasePortFromCode("current-test-code", threads)
		for port := base; port <= base+threads; port++ {
			if !ac.Allow("127.0.0.1", port) {
				t.Fatalf("relay port %d denied", port)
			}
		}
		if ac.Allow("127.0.0.1", base+threads+1) {
			t.Fatalf("receiver allowed an unused relay port for %d threads", threads)
		}
	}
}
