package comm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestCommWriteReturnsPayloadByteCount(t *testing.T) {
	left, right := net.Pipe()
	sender := New(shortWriteConn{Conn: left, maxWrite: 3})
	receiver := New(right)
	defer sender.Close()
	defer receiver.Close()

	payload := []byte("payload byte count excludes framing")
	received := make(chan error, 1)
	go func() {
		data, err := receiver.Receive()
		if err == nil && !bytes.Equal(data, payload) {
			err = io.ErrUnexpectedEOF
		}
		received <- err
	}()

	n, err := sender.Write(payload)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(payload) {
		t.Fatalf("Write() returned %d for %d payload bytes", n, len(payload))
	}
	if err := <-received; err != nil {
		t.Fatalf("receive framed payload: %v", err)
	}
}

func TestCommWriteContextCancelsBlockedWrite(t *testing.T) {
	left, right := net.Pipe()
	sender := New(left)
	defer sender.Close()
	defer right.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := sender.WriteContext(ctx, []byte("blocked control frame"), time.Now().Add(time.Hour))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WriteContext() error = %v, want deadline exceeded", err)
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("context error = %v, want deadline exceeded", ctx.Err())
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("WriteContext() took %s to observe cancellation", elapsed)
	}
}
