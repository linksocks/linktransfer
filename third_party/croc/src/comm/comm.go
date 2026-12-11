package comm

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	log "github.com/linksocks/linktransfer/third_party/croc/src/log"
	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
	"github.com/magisterquis/connectproxy"
	"golang.org/x/net/proxy"
)

var (
	Socks5Proxy   string
	HttpProxy     string
	proxyConfigMu sync.RWMutex
)

func SetSocks5Proxy(address string) {
	proxyConfigMu.Lock()
	Socks5Proxy = address
	proxyConfigMu.Unlock()
}

func ClearSocks5Proxy(address string) {
	proxyConfigMu.Lock()
	if Socks5Proxy == address {
		Socks5Proxy = ""
	}
	proxyConfigMu.Unlock()
}

func SetHttpProxy(address string) {
	proxyConfigMu.Lock()
	HttpProxy = address
	proxyConfigMu.Unlock()
}

func ClearHttpProxy(address string) {
	proxyConfigMu.Lock()
	if HttpProxy == address {
		HttpProxy = ""
	}
	proxyConfigMu.Unlock()
}

func proxyAddresses() (string, string) {
	proxyConfigMu.RLock()
	defer proxyConfigMu.RUnlock()
	return Socks5Proxy, HttpProxy
}

var MAGIC_BYTES = []byte("croc")

const maxCommMessageSize = 64 << 20

const commIdleTimeout = 3 * time.Hour

func validateCommMessageSize(size uint64) error {
	if size > maxCommMessageSize {
		return fmt.Errorf("message size %d exceeds maximum %d", size, maxCommMessageSize)
	}
	return nil
}

// Comm is some basic TCP communication
type Comm struct {
	connection net.Conn
	writeMu    sync.Mutex
}

// NewConnection gets a new comm to a tcp address
func NewConnection(address string, timelimit ...time.Duration) (*Comm, error) {
	return NewConnectionCtx(context.Background(), address, timelimit...)
}

func NewConnectionCtx(ctx context.Context, address string, timelimit ...time.Duration) (c *Comm, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tlimit := 30 * time.Second
	if len(timelimit) > 0 {
		tlimit = timelimit[0]
	}
	dialCtx := ctx
	cancel := func() {}
	if tlimit > 0 {
		dialCtx, cancel = context.WithTimeout(ctx, tlimit)
	}
	defer cancel()

	socksProxy, httpProxy := proxyAddresses()
	var connection net.Conn
	if socksProxy != "" && !utils.IsLocalIP(address) {
		if !strings.Contains(socksProxy, `://`) {
			socksProxy = `socks5://` + socksProxy
		}
		proxyURL, parseErr := url.Parse(socksProxy)
		if parseErr != nil {
			return nil, fmt.Errorf("unable to parse socks proxy url: %w", parseErr)
		}
		forward := newContextForwardDialer(dialCtx)
		dialer, dialerErr := proxy.FromURL(proxyURL, forward)
		if dialerErr != nil {
			return nil, fmt.Errorf("proxy failed: %w", dialerErr)
		}
		connection, err = dialProxyContext(dialCtx, dialer, address, forward)
	} else if httpProxy != "" && !utils.IsLocalIP(address) {
		if !strings.Contains(httpProxy, `://`) {
			httpProxy = `http://` + httpProxy
		}
		proxyURL, parseErr := url.Parse(httpProxy)
		if parseErr != nil {
			return nil, fmt.Errorf("unable to parse http proxy url: %w", parseErr)
		}
		forward := newContextForwardDialer(dialCtx)
		dialer, dialerErr := connectproxy.New(proxyURL, forward)
		if dialerErr != nil {
			return nil, fmt.Errorf("proxy failed: %w", dialerErr)
		}
		connection, err = dialProxyContext(dialCtx, dialer, address, forward)
	} else {
		dialer := net.Dialer{Timeout: tlimit}
		connection, err = dialer.DialContext(dialCtx, "tcp", address)
	}
	if err != nil {
		return nil, fmt.Errorf("comm.NewConnection failed: %w", err)
	}
	if err := dialCtx.Err(); err != nil {
		_ = connection.Close()
		return nil, err
	}
	c = New(connection)
	log.Debugf("connected to '%s'", address)
	return c, nil
}

type contextForwardDialer struct {
	ctx   context.Context
	mu    sync.Mutex
	stops []func() bool
}

func newContextForwardDialer(ctx context.Context) *contextForwardDialer {
	return &contextForwardDialer{ctx: ctx}
}

func (d *contextForwardDialer) Dial(network, address string) (net.Conn, error) {
	return d.DialContext(d.ctx, network, address)
}

func (d *contextForwardDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if ctx == nil {
		ctx = d.ctx
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	d.mu.Lock()
	d.stops = append(d.stops, stop)
	d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func (d *contextForwardDialer) release() {
	d.mu.Lock()
	stops := d.stops
	d.stops = nil
	d.mu.Unlock()
	for _, stop := range stops {
		stop()
	}
}

func dialProxyContext(ctx context.Context, dialer proxy.Dialer, address string, forward *contextForwardDialer) (net.Conn, error) {
	var conn net.Conn
	var err error
	if contextDialer, ok := dialer.(proxy.ContextDialer); ok {
		conn, err = contextDialer.DialContext(ctx, "tcp", address)
	} else {
		conn, err = dialer.Dial("tcp", address)
	}
	if forward != nil {
		forward.release()
	}
	if err != nil {
		if conn != nil {
			_ = conn.Close()
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// New returns a new comm
func New(c net.Conn) *Comm {
	if err := c.SetReadDeadline(time.Now().Add(commIdleTimeout)); err != nil {
		log.Warnf("error setting read deadline: %v", err)
	}
	if err := c.SetDeadline(time.Now().Add(commIdleTimeout)); err != nil {
		log.Warnf("error setting overall deadline: %v", err)
	}
	if err := c.SetWriteDeadline(time.Now().Add(commIdleTimeout)); err != nil {
		log.Errorf("error setting write deadline: %v", err)
	}
	comm := new(Comm)
	comm.connection = c
	return comm
}

// Connection returns the net.Conn connection
func (c *Comm) Connection() net.Conn {
	return c.connection
}

// Close closes the connection
func (c *Comm) Close() {
	if err := c.connection.Close(); err != nil {
		// Double-close is common during teardown; do not alarm users.
		msg := err.Error()
		if strings.Contains(msg, "use of closed network connection") ||
			strings.Contains(msg, "connection reset") {
			log.Debugf("error closing connection: %v", err)
			return
		}
		log.Warnf("error closing connection: %v", err)
	}
}

func (c *Comm) Write(b []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.writeFrameContext(context.Background(), b, true)
}

// WriteContext writes one framed message and interrupts a blocked write when ctx is cancelled.
func (c *Comm) WriteContext(ctx context.Context, b []byte, deadline time.Time) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := c.connection.SetWriteDeadline(deadline); err != nil {
		return 0, fmt.Errorf("connection.SetWriteDeadline failed: %w", err)
	}
	if ctx.Done() == nil {
		defer c.connection.SetWriteDeadline(time.Time{})
		return c.writeFrameContext(ctx, b, false)
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = c.connection.SetWriteDeadline(time.Now())
		close(cancelled)
	})
	defer func() {
		if !stop() {
			<-cancelled
		}
		_ = c.connection.SetWriteDeadline(time.Time{})
	}()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.writeFrameContext(ctx, b, false)
	if err != nil && ctx.Err() != nil {
		return n, ctx.Err()
	}
	return n, err
}

func (c *Comm) writeFrameContext(ctx context.Context, b []byte, refreshDeadline bool) (int, error) {
	if err := validateCommMessageSize(uint64(len(b))); err != nil {
		return 0, err
	}
	frame := make([]byte, 8+len(b))
	copy(frame[:4], MAGIC_BYTES)
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(b)))
	copy(frame[8:], b)

	frameWritten := 0
	for frameWritten < len(frame) {
		if err := ctx.Err(); err != nil {
			return max(0, min(len(b), frameWritten-8)), err
		}
		if refreshDeadline {
			if err := c.connection.SetWriteDeadline(time.Now().Add(commIdleTimeout)); err != nil {
				return max(0, min(len(b), frameWritten-8)), fmt.Errorf("connection.SetWriteDeadline failed: %w", err)
			}
		}
		written, writeErr := c.connection.Write(frame[frameWritten:])
		if written < 0 || written > len(frame)-frameWritten {
			return max(0, min(len(b), frameWritten-8)), fmt.Errorf("connection.Write returned invalid byte count %d", written)
		}
		frameWritten += written
		payloadWritten := max(0, min(len(b), frameWritten-8))
		if writeErr != nil {
			return payloadWritten, fmt.Errorf("connection.Write failed: %w", writeErr)
		}
		if written == 0 {
			return payloadWritten, io.ErrShortWrite
		}
	}
	return len(b), nil
}
func (c *Comm) Read() (buf []byte, numBytes int, bs []byte, err error) {
	return c.readUntil(time.Now().Add(commIdleTimeout))
}

func (c *Comm) ReceiveUntil(deadline time.Time) ([]byte, error) {
	b, _, _, err := c.readUntil(deadline)
	return b, err
}

func (c *Comm) readUntil(deadline time.Time) (buf []byte, numBytes int, bs []byte, err error) {
	if err = c.connection.SetReadDeadline(deadline); err != nil {
		log.Warnf("error setting read deadline: %v", err)
	}

	header := make([]byte, 4)
	_, err = io.ReadFull(c.connection, header)
	if err != nil {
		log.Debugf("initial read error: %v", err)
		return
	}
	if !bytes.Equal(header, MAGIC_BYTES) {
		err = fmt.Errorf("initial bytes are not magic: %x", header)
		return
	}

	header = make([]byte, 4)
	_, err = io.ReadFull(c.connection, header)
	if err != nil {
		log.Debugf("initial read error: %v", err)
		return
	}

	messageSize := binary.LittleEndian.Uint32(header)
	if err = validateCommMessageSize(uint64(messageSize)); err != nil {
		return
	}
	numBytes = int(messageSize)
	buf = make([]byte, numBytes)
	_, err = io.ReadFull(c.connection, buf)
	if err != nil {
		log.Debugf("consecutive read error: %v", err)
		return
	}
	return
}

// Send a message
func (c *Comm) Send(message []byte) (err error) {
	_, err = c.Write(message)
	return
}

// Receive a message
func (c *Comm) Receive() (b []byte, err error) {
	b, _, _, err = c.Read()
	return
}
