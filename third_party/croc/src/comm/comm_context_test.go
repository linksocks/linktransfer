package comm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNewConnectionCtxCancelsSOCKSHandshake(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	proxyAddress := listener.Addr().String()
	SetSocks5Proxy(proxyAddress)
	t.Cleanup(func() { ClearSocks5Proxy(proxyAddress) })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := NewConnectionCtx(ctx, "example.invalid:12345", time.Second)
		done <- err
	}()

	serverConn, err := listener.Accept()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer serverConn.Close()
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("NewConnectionCtx() succeeded after SOCKS handshake cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("NewConnectionCtx() did not stop after SOCKS handshake cancellation")
	}
}

func TestNewConnectionCtxCancelsHTTPProxyHandshake(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	proxyAddress := listener.Addr().String()
	SetHttpProxy(proxyAddress)
	t.Cleanup(func() { ClearHttpProxy(proxyAddress) })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := NewConnectionCtx(ctx, "example.invalid:12345", time.Second)
		done <- err
	}()

	serverConn, err := listener.Accept()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer serverConn.Close()

	requestLine, err := bufio.NewReader(serverConn).ReadString('\n')
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if !strings.HasPrefix(requestLine, "CONNECT example.invalid:12345 ") {
		cancel()
		t.Fatalf("proxy request = %q", requestLine)
	}
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("NewConnectionCtx() succeeded without an HTTP CONNECT response")
		}
	case <-time.After(time.Second):
		t.Fatal("NewConnectionCtx() did not stop after HTTP CONNECT cancellation")
	}
}

type shortWriteConn struct {
	net.Conn
	maxWrite int
}

func (c shortWriteConn) Write(p []byte) (int, error) {
	if len(p) > c.maxWrite {
		p = p[:c.maxWrite]
	}
	return c.Conn.Write(p)
}

type deadlineRecordingConn struct {
	net.Conn
	mu                 sync.Mutex
	readDeadline       time.Time
	writeDeadline      time.Time
	writeDeadlineCalls int
}

func (c *deadlineRecordingConn) SetDeadline(deadline time.Time) error {
	c.mu.Lock()
	c.readDeadline = deadline
	c.writeDeadline = deadline
	c.writeDeadlineCalls++
	c.mu.Unlock()
	return c.Conn.SetDeadline(deadline)
}

func (c *deadlineRecordingConn) SetReadDeadline(deadline time.Time) error {
	c.mu.Lock()
	c.readDeadline = deadline
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(deadline)
}

func (c *deadlineRecordingConn) SetWriteDeadline(deadline time.Time) error {
	c.mu.Lock()
	c.writeDeadline = deadline
	c.writeDeadlineCalls++
	c.mu.Unlock()
	return c.Conn.SetWriteDeadline(deadline)
}

func (c *deadlineRecordingConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	deadline := c.writeDeadline
	c.mu.Unlock()
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return 0, os.ErrDeadlineExceeded
	}
	return c.Conn.Write(p)
}

func (c *deadlineRecordingConn) Read([]byte) (int, error) {
	return 0, io.EOF
}

func (c *deadlineRecordingConn) currentReadDeadline() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readDeadline
}

func (c *deadlineRecordingConn) currentWriteDeadline() (time.Time, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writeDeadline, c.writeDeadlineCalls
}

func TestCommWriteHandlesShortWrites(t *testing.T) {
	left, right := net.Pipe()
	sender := New(shortWriteConn{Conn: left, maxWrite: 3})
	receiver := New(right)
	defer sender.Close()
	defer receiver.Close()

	type result struct {
		data []byte
		err  error
	}
	received := make(chan result, 1)
	go func() {
		data, err := receiver.Receive()
		received <- result{data: data, err: err}
	}()
	payload := []byte("partial writes must be completed")
	if err := sender.Send(payload); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	select {
	case res := <-received:
		if res.err != nil {
			t.Fatal(res.err)
		}
		if !bytes.Equal(res.data, payload) {
			t.Fatalf("received %q, want %q", res.data, payload)
		}
	case <-time.After(time.Second):
		t.Fatal("receiver did not get the complete frame")
	}
}

func TestCommReadRejectsOversizedFrame(t *testing.T) {
	left, right := net.Pipe()
	conn := New(left)
	defer conn.Close()
	defer right.Close()

	frameHeader := make([]byte, 8)
	copy(frameHeader[:4], MAGIC_BYTES)
	binary.LittleEndian.PutUint32(frameHeader[4:], uint32(maxCommMessageSize+1))
	writeDone := make(chan error, 1)
	go func() {
		_, err := right.Write(frameHeader)
		writeDone <- err
	}()

	_, _, _, err := conn.Read()
	if err == nil || !strings.Contains(err.Error(), "exceeds maximum") {
		t.Fatalf("Read() error = %v, want oversized-frame rejection", err)
	}
	if err := <-writeDone; err != nil {
		t.Fatalf("write frame header: %v", err)
	}
}

func TestValidateCommMessageSize(t *testing.T) {
	if err := validateCommMessageSize(maxCommMessageSize); err != nil {
		t.Fatalf("maximum valid message size was rejected: %v", err)
	}
	if err := validateCommMessageSize(maxCommMessageSize + 1); err == nil {
		t.Fatal("oversized message was accepted")
	}
}

func TestCommReadPreservesReadDeadline(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	wrapped := &deadlineRecordingConn{Conn: left}
	conn := New(wrapped)
	_, _, _, err := conn.Read()
	if !errors.Is(err, io.EOF) {
		t.Fatalf("Read() error = %v, want EOF", err)
	}
	if deadline := wrapped.currentReadDeadline(); deadline.IsZero() || time.Until(deadline) <= 0 {
		t.Fatalf("Read() cleared its read deadline: %v", deadline)
	}
}

func TestCommWriteRefreshesExpiredWriteDeadline(t *testing.T) {
	left, right := net.Pipe()
	wrapped := &deadlineRecordingConn{Conn: left}
	conn := New(wrapped)
	defer conn.Close()
	defer right.Close()

	_, initialCalls := wrapped.currentWriteDeadline()
	if err := wrapped.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}

	payload := []byte("write after the previous idle deadline")
	received := make(chan error, 1)
	go func() {
		frame := make([]byte, 8+len(payload))
		_, err := io.ReadFull(right, frame)
		received <- err
	}()

	if err := conn.Send(payload); err != nil {
		t.Fatalf("Send() did not refresh an expired write deadline: %v", err)
	}
	if err := <-received; err != nil {
		t.Fatalf("receiver did not get the complete frame: %v", err)
	}

	deadline, calls := wrapped.currentWriteDeadline()
	if calls != initialCalls+2 {
		t.Fatalf("write deadline was refreshed %d times, want one manual expiry and one refresh during Comm.Write", calls-initialCalls)
	}
	if !deadline.After(time.Now()) {
		t.Fatalf("Comm.Write left an expired write deadline: %v", deadline)
	}
}

func TestNewConnectionCtxUsesProxyForHostContainingLoopbackText(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	proxyAddress := listener.Addr().String()
	SetSocks5Proxy(proxyAddress)
	t.Cleanup(func() { ClearSocks5Proxy(proxyAddress) })

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := NewConnectionCtx(ctx, "127.0.0.1.attacker.invalid:12345", time.Second)
		done <- err
	}()

	accepted := make(chan net.Conn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- conn
	}()

	select {
	case conn := <-accepted:
		defer conn.Close()
		cancel()
		if err := <-done; err == nil {
			t.Fatal("NewConnectionCtx() succeeded without a SOCKS response")
		}
	case err := <-done:
		t.Fatalf("target host bypassed the configured SOCKS proxy: %v", err)
	case err := <-acceptErr:
		t.Fatalf("accept SOCKS proxy connection: %v", err)
	case <-time.After(time.Second):
		t.Fatal("NewConnectionCtx() did not connect to the configured SOCKS proxy")
	}
}
