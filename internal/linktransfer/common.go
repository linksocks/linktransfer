package linktransfer

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/linksocks/linksocks/linksocks"
	"github.com/linksocks/linktransfer/third_party/croc/src/comm"
	"github.com/linksocks/linktransfer/third_party/croc/src/croc"
	"github.com/linksocks/linktransfer/third_party/croc/src/tcp"
	"github.com/rs/zerolog"
	"github.com/spf13/cobra"
)

const defaultWSURL = "ws://l.zetx.tech"

func parseByteSize(value string) (int64, error) {
	value = strings.ToUpper(strings.TrimSpace(value))
	if value == "" {
		return 0, fmt.Errorf("size is empty")
	}
	var multiplier uint64 = 1
	for _, unit := range []struct {
		suffix string
		value  uint64
	}{
		{suffix: "KIB", value: 1 << 10},
		{suffix: "MIB", value: 1 << 20},
		{suffix: "GIB", value: 1 << 30},
		{suffix: "TIB", value: 1 << 40},
		{suffix: "KB", value: 1000},
		{suffix: "MB", value: 1000 * 1000},
		{suffix: "GB", value: 1000 * 1000 * 1000},
		{suffix: "TB", value: 1000 * 1000 * 1000 * 1000},
		{suffix: "K", value: 1 << 10},
		{suffix: "M", value: 1 << 20},
		{suffix: "G", value: 1 << 30},
		{suffix: "T", value: 1 << 40},
		{suffix: "B", value: 1},
	} {
		if strings.HasSuffix(value, unit.suffix) {
			value = strings.TrimSpace(strings.TrimSuffix(value, unit.suffix))
			multiplier = unit.value
			break
		}
	}
	amount, err := strconv.ParseUint(value, 10, 64)
	const maxInt64 = uint64(1<<63 - 1)
	if err != nil || amount == 0 || amount > maxInt64/multiplier {
		return 0, fmt.Errorf("invalid size %q: use a positive integer with B, KiB, MiB, GiB or TiB suffix", value)
	}
	return int64(amount * multiplier), nil
}

func writeSendInstructions(w io.Writer, commands []receiverCommand) {
	fmt.Fprintf(w, "\nOn the other computer, choose the command for its shell:\n%s\n", formatReceiverCommands(commands))
}

func writeTransferComplete(w io.Writer) {
	fmt.Fprintln(w, "Transfer complete.")
}

const (
	relayPortMin = 20000
	// Keep the range below the ephemeral port pool (Linux: 32768-60999,
	// macOS/Windows: 49152-65535) so outbound connections can never
	// steal a relay port via EADDRINUSE.
	relayPortMax   = 32000
	defaultThreads = 4
	maxThreads     = 32
)

func validateThreadCount(threads int) error {
	if threads < 1 || threads > maxThreads {
		return fmt.Errorf("--threads must be between 1 and %d", maxThreads)
	}
	return nil
}

type tunnelOptions struct {
	URL        string
	Debug      bool
	Threads    int
	DirectMode string
}

func tokenFromCode(code string) string {
	h := sha256.Sum256([]byte("lt:" + code))
	return hex.EncodeToString(h[:16])
}

func relayBasePortFromCode(code string, threads int) int {
	h := sha256.Sum256([]byte("lt:relay:" + code))
	v := binary.BigEndian.Uint32(h[:4])

	totalPorts := threads + 1 // control port + one data port per thread
	slots := (relayPortMax - relayPortMin + 1 - totalPorts) / totalPorts
	if slots < 1 {
		return relayPortMin
	}
	slot := int(v % uint32(slots))
	return relayPortMin + slot*totalPorts
}

func relayPortsFromBase(basePort, numPorts int) []string {
	ports := make([]string, 0, numPorts+1)
	for i := 0; i <= numPorts; i++ {
		ports = append(ports, strconv.Itoa(basePort+i))
	}
	return ports
}

func relayPortsFromCode(code string, threads int) []string {
	return relayPortsFromBase(relayBasePortFromCode(code, threads), threads)
}
func newLinksocksLogger(debug bool) zerolog.Logger {
	output := zerolog.ConsoleWriter{Out: os.Stderr, TimeFormat: time.RFC3339}
	if !debug {
		output.PartsExclude = []string{
			zerolog.TimestampFieldName,
		}
	}
	logger := zerolog.New(output).With().Timestamp().Logger()
	if debug {
		logger = logger.Level(zerolog.DebugLevel)
	} else {
		logger = logger.Level(zerolog.Disabled)
	}
	return logger
}

func applyDirectMode(opt *linksocks.ClientOption, raw string) error {
	if strings.TrimSpace(raw) == "" {
		raw = string(linksocks.DirectModeAuto)
	}
	mode, err := linksocks.ParseDirectMode(raw)
	if err != nil {
		return err
	}
	opt.WithDirectMode(mode)
	return nil
}

// relayEgressAccessControl builds the destination rule that confines tunnel
// traffic to the relay ports derived from the transfer code. The connecting
// (receiver) side may only reach the local relay on loopback, never arbitrary
// addresses or ports through the tunnel.
func relayEgressAccessControl(code string, threads int) (*linksocks.AccessControl, error) {
	return relayAccessControl(code, threads, threads)
}

func relayReceiverAccessControl(code string, threads int) (*linksocks.AccessControl, error) {
	return relayEgressAccessControl(code, threads)
}

func relayAccessControl(code string, threads, dataPorts int) (*linksocks.AccessControl, error) {
	base := relayBasePortFromCode(code, threads)
	ports := relayPortsFromBase(base, dataPorts)
	lo, err := strconv.Atoi(ports[0])
	if err != nil {
		return nil, err
	}
	hi, err := strconv.Atoi(ports[len(ports)-1])
	if err != nil {
		return nil, err
	}
	return linksocks.NewAccessControl([]linksocks.AccessRule{
		{
			Addrs: []string{"127.0.0.1", "::1"},
			Ports: []linksocks.PortSpec{linksocks.PortRange(lo, hi)},
		},
	})
}

type tunnelRuntime struct {
	close          func()
	partnerCount   func() int
	disconnected   func() <-chan struct{}
	awaitTransport func(context.Context) error
}

type localRelayRuntime struct {
	ports       []string
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	failed      chan struct{}
	failureMu   sync.Mutex
	failure     error
	failureOnce sync.Once
}

func (r *localRelayRuntime) fail(err error) {
	if err == nil {
		return
	}
	r.failureOnce.Do(func() {
		r.failureMu.Lock()
		r.failure = err
		r.failureMu.Unlock()
		close(r.failed)
		r.cancel()
	})
}

func (r *localRelayRuntime) failureError() error {
	r.failureMu.Lock()
	defer r.failureMu.Unlock()
	return r.failure
}

func (r *localRelayRuntime) close() {
	if r == nil {
		return
	}
	r.cancel()
	r.wg.Wait()
}
func startSenderTunnel(ctx context.Context, t tunnelOptions, code, token string) (*tunnelRuntime, error) {
	logger := newLinksocksLogger(t.Debug)

	opt := linksocks.DefaultClientOption().
		WithWSURL(t.URL).
		WithReverse(true).
		WithSocksHost("127.0.0.1").
		WithSocksPort(0).
		WithSocksWaitServer(true).
		WithReconnect(true).
		WithLogger(logger)
	if err := applyDirectMode(opt, t.DirectMode); err != nil {
		return nil, err
	}

	// The sender performs the outbound dial for every tunnel request; confine
	// it to the local relay ports so a remote peer can never reach beyond the
	// croc transfer.
	ac, err := relayEgressAccessControl(code, t.Threads)
	if err != nil {
		return nil, err
	}
	opt.WithDialAccessControl(ac)

	client := linksocks.NewLinkSocksClient(os.Getenv("LINKSOCKS_TOKEN"), opt)
	// The connector must be unregistered before closing its WebSocket, even when the transfer is canceled.
	tunnelCtx, cancelTunnel := context.WithCancel(context.WithoutCancel(ctx))
	stopStartup := context.AfterFunc(ctx, cancelTunnel)
	if err := client.WaitReady(tunnelCtx, 0); err != nil {
		stopStartup()
		cancelTunnel()
		client.Close()
		return nil, fmt.Errorf("tunnel failed: %w", err)
	}
	if !stopStartup() || ctx.Err() != nil {
		cancelTunnel()
		client.Close()
		return nil, ctx.Err()
	}
	if _, err := client.AddConnector(token); err != nil {
		cancelTunnel()
		client.Close()
		return nil, fmt.Errorf("register connector token: %w", err)
	}
	closeTunnel := func() {
		if err := client.RemoveConnector(token); err != nil {
			logger.Debug().Err(err).Msg("Failed to unregister connector")
		}
		cancelTunnel()
		client.Close()
	}
	if err := ctx.Err(); err != nil {
		closeTunnel()
		return nil, err
	}

	return &tunnelRuntime{
		close:        closeTunnel,
		partnerCount: client.GetPartnersCount,
		disconnected: client.DisconnectedChan,
	}, nil
}

func startReceiverTunnel(ctx context.Context, t tunnelOptions, code, token string) (*tunnelRuntime, error) {
	socksHost := "127.0.0.1"
	const socksMaxTries = 5

	logger := newLinksocksLogger(t.Debug)

	var client *linksocks.LinkSocksClient
	var socksPort int
	var directOnly bool

	// Restrict the SOCKS5 entry to the relay ports only, so the connecting
	// side cannot use the tunnel to reach non-croc destinations.
	ac, err := relayReceiverAccessControl(code, t.Threads)
	if err != nil {
		return nil, err
	}

	for i := 0; i < socksMaxTries; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ln, err := net.Listen("tcp4", net.JoinHostPort(socksHost, "0"))
		if err != nil {
			return nil, fmt.Errorf("allocate SOCKS5 port: %w", err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		if err := ln.Close(); err != nil {
			return nil, fmt.Errorf("release temporary SOCKS5 listener: %w", err)
		}

		opt := linksocks.DefaultClientOption().
			WithWSURL(t.URL).
			WithReverse(false).
			WithSocksHost(socksHost).
			WithSocksPort(port).
			WithSocksWaitServer(true).
			WithReconnect(true).
			// The relay rejects the transfer token until the sender has
			// registered it, so keep retrying: `recv` may start before `send`.
			WithRetryAuthFailure(true).
			WithLogger(logger).
			WithEntryAccessControl(ac)
		if err := applyDirectMode(opt, t.DirectMode); err != nil {
			return nil, err
		}

		c := linksocks.NewLinkSocksClient(token, opt)
		if err := c.WaitReady(ctx, 0); err != nil {
			c.Close()
			if errors.Is(err, syscall.EADDRINUSE) {
				continue
			}
			return nil, fmt.Errorf("tunnel failed: %w", err)
		}
		client = c
		socksPort = port
		directOnly = opt.DirectMode == linksocks.DirectModeDirectOnly
		break
	}

	if client == nil {
		return nil, fmt.Errorf("could not allocate an available SOCKS5 port after %d attempts", socksMaxTries)
	}

	proxyAddress := fmt.Sprintf("%s:%d", socksHost, socksPort)
	comm.SetSocks5Proxy(proxyAddress)
	runtime := &tunnelRuntime{
		close: func() {
			client.Close()
			comm.ClearSocks5Proxy(proxyAddress)
		},
		partnerCount: client.GetPartnersCount,
		disconnected: client.DisconnectedChan,
	}
	if directOnly {
		runtime.awaitTransport = func(ctx context.Context) error {
			return waitForDirectDataplane(ctx, client.GetPartnersCount, client.DataPath, 15*time.Second)
		}
	}
	return runtime, nil
}

func waitForDirectDataplane(ctx context.Context, partnerCount func() int, dataPath func() string, timeout time.Duration) error {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var connectedAt time.Time
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if partnerCount != nil && partnerCount() > 0 {
			if connectedAt.IsZero() {
				connectedAt = time.Now()
			}
			if dataPath != nil && dataPath() == "direct" {
				return nil
			}
			if timeout > 0 && time.Since(connectedAt) >= timeout {
				return fmt.Errorf("direct-only: timed out waiting for a usable direct connection")
			}
		} else {
			connectedAt = time.Time{}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func setupLocalRelay(ctx context.Context, basePort, numPorts int, password string) (*localRelayRuntime, error) {
	ports := relayPortsFromBase(basePort, numPorts)
	listeners := make([]net.Listener, 0, len(ports))
	lc := net.ListenConfig{}
	for _, p := range ports {
		ln, err := lc.Listen(ctx, "tcp4", net.JoinHostPort("127.0.0.1", p))
		if err != nil {
			for _, reserved := range listeners {
				_ = reserved.Close()
			}
			return nil, fmt.Errorf("port %s is not available on 127.0.0.1 (need %d consecutive ports starting at %d): %w", p, len(ports), basePort, err)
		}
		listeners = append(listeners, ln)
	}

	relayCtx, cancel := context.WithCancel(ctx)
	runtime := &localRelayRuntime{
		ports:  ports,
		ctx:    relayCtx,
		cancel: cancel,
		failed: make(chan struct{}),
	}
	tcpPorts := strings.Join(ports[1:], ",")
	for i, listener := range listeners {
		var banner []string
		if i == 0 {
			banner = []string{tcpPorts}
		}
		runtime.wg.Add(1)
		go func(ln net.Listener, banner []string) {
			defer runtime.wg.Done()
			err := tcp.RunListenerCtx(relayCtx, "warn", ln, password, banner...)
			if relayCtx.Err() == nil {
				if err == nil {
					err = fmt.Errorf("listener stopped unexpectedly")
				}
				runtime.fail(fmt.Errorf("relay listener %s: %w", ln.Addr(), err))
			}
		}(listener, banner)
	}

	ready := make(chan string, len(ports))
	for _, port := range ports {
		runtime.wg.Add(1)
		go func(port string) {
			defer runtime.wg.Done()
			address := net.JoinHostPort("127.0.0.1", port)
			ticker := time.NewTicker(50 * time.Millisecond)
			defer ticker.Stop()
			for {
				if err := tcp.PingServer(address); err == nil {
					select {
					case ready <- port:
					case <-relayCtx.Done():
					}
					return
				}
				select {
				case <-relayCtx.Done():
					return
				case <-ticker.C:
				}
			}
		}(port)
	}

	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	readyPorts := make(map[string]bool, len(ports))
	for len(readyPorts) < len(ports) {
		select {
		case port := <-ready:
			readyPorts[port] = true
		case <-runtime.failed:
			err := runtime.failureError()
			runtime.close()
			return nil, fmt.Errorf("local relay failed during startup: %w", err)
		case <-relayCtx.Done():
			runtime.close()
			if err := runtime.failureError(); err != nil {
				return nil, fmt.Errorf("local relay failed during startup: %w", err)
			}
			return nil, fmt.Errorf("local relay startup canceled: %w", relayCtx.Err())
		case <-timer.C:
			missing := make([]string, 0, len(ports)-len(readyPorts))
			for _, port := range ports {
				if !readyPorts[port] {
					missing = append(missing, port)
				}
			}
			runtime.close()
			return nil, fmt.Errorf("local relay did not become ready on ports %s", strings.Join(missing, ", "))
		}
	}
	return runtime, nil
}
func applyCommonCrocOptions(ops *croc.Options) {
	croc.Debug(false)
	if hostname, err := os.Hostname(); err == nil && hostname != "" {
		ops.DisplayName = hostname
	} else {
		ops.DisplayName = "unknown"
	}
	ops.Debug = false
	ops.DisableLocal = true
	ops.OnlyLocal = false
	ops.RelayAddress = "127.0.0.1"
	ops.RelayAddress6 = ""
	ops.Curve = "p256"
	ops.HashAlgorithm = "xxhash"
}

func addTunnelFlags(cmd *cobra.Command, t *tunnelOptions) {
	cmd.Flags().StringVarP(&t.URL, "url", "u", defaultWSURL, "Relay linksocks server URL")
	cmd.Flags().IntVar(&t.Threads, "threads", defaultThreads, "Number of parallel transfer threads")
	cmd.Flags().BoolVar(&t.Debug, "debug", false, "Enable debug logs")
	cmd.Flags().StringVarP(&t.DirectMode, "direct-mode", "m", string(linksocks.DirectModeAuto), "Direct connection mode: auto, relay-only, or direct-only")
}
