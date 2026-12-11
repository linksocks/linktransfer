package comm

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

type cancelAfterShortWriteConn struct {
	cancel context.CancelFunc
	writes int
}

func (c *cancelAfterShortWriteConn) Read([]byte) (int, error) { return 0, io.EOF }

func (c *cancelAfterShortWriteConn) Write(p []byte) (int, error) {
	c.writes++
	if c.writes == 1 {
		c.cancel()
		return 1, nil
	}
	return len(p), nil
}

func (c *cancelAfterShortWriteConn) Close() error                     { return nil }
func (c *cancelAfterShortWriteConn) LocalAddr() net.Addr              { return testAddr("local") }
func (c *cancelAfterShortWriteConn) RemoteAddr() net.Addr             { return testAddr("remote") }
func (c *cancelAfterShortWriteConn) SetDeadline(time.Time) error      { return nil }
func (c *cancelAfterShortWriteConn) SetReadDeadline(time.Time) error  { return nil }
func (c *cancelAfterShortWriteConn) SetWriteDeadline(time.Time) error { return nil }

type testAddr string

func (a testAddr) Network() string { return "test" }
func (a testAddr) String() string  { return string(a) }

func TestWriteContextStopsBeforeWritingAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	conn := &cancelAfterShortWriteConn{cancel: cancel}
	client := New(conn)

	_, err := client.WriteContext(ctx, []byte("payload"), time.Now().Add(time.Second))
	if err == nil {
		t.Fatal("WriteContext() succeeded after the context was cancelled")
	}
	if conn.writes != 1 {
		t.Fatalf("WriteContext performed %d writes after cancellation, want exactly 1", conn.writes)
	}
}
