package comm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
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
	mu           sync.Mutex
	readDeadline time.Time
}

func (c *deadlineRecordingConn) SetDeadline(deadline time.Time) error {
	c.mu.Lock()
	c.readDeadline = deadline
	c.mu.Unlock()
	return c.Conn.SetDeadline(deadline)
}

func (c *deadlineRecordingConn) SetReadDeadline(deadline time.Time) error {
	c.mu.Lock()
	c.readDeadline = deadline
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(deadline)
}

func (c *deadlineRecordingConn) Read([]byte) (int, error) {
	return 0, io.EOF
}

func (c *deadlineRecordingConn) currentReadDeadline() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readDeadline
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
