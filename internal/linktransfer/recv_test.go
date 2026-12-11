package linktransfer

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linksocks/linksocks/linksocks"
	"github.com/linksocks/linktransfer/third_party/croc/src/croc"
)

func TestIsPeerGoneError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "closed connection", err: errors.New("read tcp 127.0.0.1:19698: use of closed network connection"), want: true},
		{name: "reset connection", err: errors.New("read tcp: connection reset by peer"), want: true},
		{name: "closed network", err: net.ErrClosed, want: true},
		{name: "eof", err: io.EOF, want: true},
		{name: "bad password", err: errors.New("password mismatch"), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPeerGoneError(tt.err); got != tt.want {
				t.Fatalf("isPeerGoneError() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsLocalWriteError(t *testing.T) {
	cause := errors.New("disk is full")
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "typed write error", err: &croc.FileOperationError{Operation: "write file", Path: "/tmp/output", Err: cause}, want: true},
		{name: "typed close error", err: &croc.FileOperationError{Operation: "close file", Path: "/tmp/output", Err: cause}, want: true},
		{name: "legacy create error", err: errors.New("could not create output: permission denied"), want: true},
		{name: "network error", err: errors.New("connection reset by peer"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isLocalWriteError(tt.err); got != tt.want {
				t.Fatalf("isLocalWriteError() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsRemoteLocalFileError(t *testing.T) {
	if !isRemoteLocalFileError(errors.New("peer error: local file operation failed: could not write file output: disk is full")) {
		t.Fatal("remote local file error should be terminal")
	}
	if isRemoteLocalFileError(errors.New("peer error: receiver disconnected")) {
		t.Fatal("peer disconnect should not be classified as a local file error")
	}
}

func TestTransferSessionActive(t *testing.T) {
	if !transferSessionActive(false, 0, errors.New("use of closed network connection")) {
		t.Fatal("closed network connection should keep a transfer retryable")
	}
	if !transferSessionActive(false, 1, errors.New("connection failed")) {
		t.Fatal("a paired tunnel should keep a transfer retryable")
	}
	if transferSessionActive(false, 0, errors.New("bad password")) {
		t.Fatal("an authentication failure should not start persistent retries")
	}
}

func TestTransferResultAfterPeerDisconnect(t *testing.T) {
	peerErr := errors.New("sender is gone")
	if got := transferResultAfterPeerDisconnect(peerErr, context.Canceled); !errors.Is(got, peerErr) {
		t.Fatalf("transferResultAfterPeerDisconnect() = %v, want %v", got, peerErr)
	}
	if got := transferResultAfterPeerDisconnect(peerErr, nil); got != nil {
		t.Fatalf("transferResultAfterPeerDisconnect() = %v, want nil", got)
	}
	transferErr := errors.New("checksum mismatch")
	if got := transferResultAfterPeerDisconnect(peerErr, transferErr); !errors.Is(got, transferErr) {
		t.Fatalf("transferResultAfterPeerDisconnect() = %v, want %v", got, transferErr)
	}
}

func TestRecvCommandHasOverwriteFlag(t *testing.T) {
	cmd := newRecvCmd(context.Background())
	if err := cmd.ParseFlags([]string{"--overwrite"}); err != nil {
		t.Fatalf("ParseFlags() error = %v", err)
	}
	value, err := cmd.Flags().GetBool("overwrite")
	if err != nil {
		t.Fatalf("GetBool(overwrite) error = %v", err)
	}
	if !value {
		t.Fatal("overwrite flag should be enabled")
	}
}

func TestYesAndOverwriteUseAutomaticPathConflictResolution(t *testing.T) {
	yesOptions := buildRecvOptions("test-code", 4, false, true, false, false)
	if !yesOptions.Overwrite {
		t.Fatal("--yes must enable automatic path conflict resolution")
	}

	var overwriteOptions croc.Options
	configureRecvAttemptOptions(&overwriteOptions, true, false)
	if !overwriteOptions.Overwrite {
		t.Fatal("--overwrite must enable automatic path conflict resolution")
	}
}

func TestApplyDirectMode(t *testing.T) {
	opt := linksocks.DefaultClientOption()
	if err := applyDirectMode(opt, "relay-only"); err != nil {
		t.Fatalf("applyDirectMode() error = %v", err)
	}
	if opt.DirectMode != linksocks.DirectModeRelayOnly {
		t.Fatalf("applyDirectMode() set %q, want %q", opt.DirectMode, linksocks.DirectModeRelayOnly)
	}

	if err := applyDirectMode(opt, ""); err != nil {
		t.Fatalf("applyDirectMode() with empty mode error = %v", err)
	}
	if opt.DirectMode != linksocks.DirectModeAuto {
		t.Fatalf("empty direct mode set %q, want %q", opt.DirectMode, linksocks.DirectModeAuto)
	}
}

func TestRelayEgressAccessControl(t *testing.T) {
	ac, err := relayEgressAccessControl("test-code", 4)
	if err != nil {
		t.Fatalf("relayEgressAccessControl() error = %v", err)
	}
	if ac.Empty() {
		t.Fatal("relayEgressAccessControl() must configure a restriction")
	}

	// Same port layout as setupLocalRelay: control + one data port per thread.
	base := relayBasePortFromCode("test-code", 4)
	ports := relayPortsFromBase(base, 4)
	lo, _ := strconv.Atoi(ports[0])
	hi, _ := strconv.Atoi(ports[len(ports)-1])

	// Every relay port on loopback is reachable.
	for _, p := range []int{lo, (lo + hi) / 2, hi} {
		if !ac.Allow("127.0.0.1", p) {
			t.Fatalf("loopback relay port %d should be allowed", p)
		}
		if !ac.Allow("localhost", p) {
			t.Fatalf("localhost relay port %d should be allowed", p)
		}
	}

	// Non-relay ports must be rejected.
	for _, p := range []int{22, 80, 443, 65535, lo - 1, hi + 1} {
		if ac.Allow("127.0.0.1", p) {
			t.Fatalf("non-relay port %d must be blocked", p)
		}
	}

	// Non-loopback destinations must be rejected even on relay ports.
	if ac.Allow("192.168.1.5", lo) {
		t.Fatal("non-loopback address must be blocked")
	}
}

func TestWaitForTransferAfterPeerDisconnectPrefersCompletion(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	done <- nil
	peerErr := errors.New("receiver is gone")

	if got := waitForTransferAfterPeerDisconnect(done, peerErr, cancel); got != nil {
		t.Fatalf("waitForTransferAfterPeerDisconnect() = %v, want nil", got)
	}
	select {
	case <-ctx.Done():
		t.Fatal("completed transfer should not be canceled")
	default:
	}
}

func TestPeerDisconnectDoesNotRetryUnstoppedTransfer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error)
	err := waitForTransferAfterPeerDisconnect(done, io.EOF, cancel)
	if ctx.Err() == nil {
		t.Fatal("old transfer was not canceled")
	}
	if !isPermanentTransferError(err) {
		t.Fatalf("retry allowed while the previous transfer is still running: %v", err)
	}
}

func TestWatchPeerDisconnectIgnoresStaleClosedSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	staleDisconnected := make(chan struct{})
	close(staleDisconnected)
	var partners atomic.Int32
	partners.Store(1)

	trt := &tunnelRuntime{
		partnerCount: func() int {
			return int(partners.Load())
		},
		disconnected: func() <-chan struct{} {
			return staleDisconnected
		},
	}

	done := watchPeerDisconnect(ctx, trt, "sender", true)
	select {
	case err := <-done:
		t.Fatalf("watchPeerDisconnect() returned from stale signal: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	partners.Store(0)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("watchPeerDisconnect() returned nil error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watchPeerDisconnect() did not detect the lost partner")
	}
}

func TestWatchPeerDisconnectDetectsPartnerLostBeforeWatcherStarts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var partners atomic.Int32
	partners.Store(1)
	trt := &tunnelRuntime{
		partnerCount: func() int {
			return int(partners.Load())
		},
	}

	initiallySeen := trt.partnerCount() > 0
	partners.Store(0)
	done := watchPeerDisconnect(ctx, trt, "sender", initiallySeen)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("watchPeerDisconnect() returned nil error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("watchPeerDisconnect() missed a partner that disconnected before the watcher started")
	}
}

func TestReceiverTunnelWaitsForSender(t *testing.T) {
	wsURL := startLocalWSRelay(t)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		trt, err := startReceiverTunnel(ctx, tunnelOptions{URL: wsURL, Threads: 4, DirectMode: "relay-only"}, "wait-code-123", "unregistered-token")
		if trt != nil {
			trt.close()
		}
		done <- err
	}()

	select {
	case err := <-done:
		cancel()
		t.Fatalf("startReceiverTunnel returned %v before the sender registered its token", err)
	case <-time.After(1500 * time.Millisecond):
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("startReceiverTunnel error = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("startReceiverTunnel did not return after cancellation")
	}
}

func TestConfigureRecvAttemptOptions(t *testing.T) {
	var ops croc.Options
	configureRecvAttemptOptions(&ops, false, false)
	if ops.Overwrite || ops.AutoResume {
		t.Fatal("first receive attempt should neither overwrite nor auto-resume")
	}

	configureRecvAttemptOptions(&ops, false, true)
	if ops.Overwrite || !ops.AutoResume {
		t.Fatal("reconnected receive attempt should auto-resume partial files")
	}

	configureRecvAttemptOptions(&ops, true, true)
	if !ops.Overwrite || !ops.AutoResume {
		t.Fatal("reconnect should retain overwrite authorization and allow verified resume")
	}
}

func TestRecvCommandHint(t *testing.T) {
	defaults := recvCommand("abc123", tunnelOptions{
		URL:     defaultWSURL,
		Threads: defaultThreads,
	})
	if defaults != `lt recv "abc123"` {
		t.Fatalf("default hint = %q, want %q", defaults, `lt recv "abc123"`)
	}

	custom := recvCommand("abc 123", tunnelOptions{
		URL:        "wss://relay.example:9000/path?token=a&mode=b",
		Threads:    8,
		DirectMode: "relay-only",
	})
	want := `lt recv "abc 123" --url "wss://relay.example:9000/path?token=a&mode=b" --threads 8 --direct-mode relay-only`
	if custom != want {
		t.Fatalf("custom hint = %q, want %q", custom, want)
	}
}
