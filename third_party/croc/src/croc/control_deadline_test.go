package croc

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/comm"
	"github.com/linksocks/linktransfer/third_party/croc/src/message"
)

type controlDeadlineConn struct {
	net.Conn
	mu              sync.Mutex
	writeDeadline   time.Time
	deadlineAtWrite time.Time
}

func (c *controlDeadlineConn) SetDeadline(deadline time.Time) error {
	c.mu.Lock()
	c.writeDeadline = deadline
	c.mu.Unlock()
	return c.Conn.SetDeadline(deadline)
}

func (c *controlDeadlineConn) SetWriteDeadline(deadline time.Time) error {
	c.mu.Lock()
	c.writeDeadline = deadline
	c.mu.Unlock()
	return c.Conn.SetWriteDeadline(deadline)
}

func (c *controlDeadlineConn) Write(data []byte) (int, error) {
	c.mu.Lock()
	c.deadlineAtWrite = c.writeDeadline
	c.mu.Unlock()
	return c.Conn.Write(data)
}

func (c *controlDeadlineConn) observedDeadline() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deadlineAtWrite
}

func TestSendControlContextUsesCallerDeadline(t *testing.T) {
	left, right := net.Pipe()
	wrapped := &controlDeadlineConn{Conn: left}
	control := comm.New(wrapped)
	receiver := comm.New(right)
	defer control.Close()
	defer receiver.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	expected, ok := ctx.Deadline()
	if !ok {
		t.Fatal("test context has no deadline")
	}

	client := &Client{
		conn:      []*comm.Comm{control},
		controlMu: &sync.Mutex{},
	}
	received := make(chan error, 1)
	go func() {
		_, err := receiver.Receive()
		received <- err
	}()

	if err := client.sendControlContext(ctx, message.Message{Type: message.TypeProgress}); err != nil {
		t.Fatal(err)
	}
	if err := <-received; err != nil {
		t.Fatal(err)
	}
	if actual := wrapped.observedDeadline(); !actual.Equal(expected) {
		t.Fatalf("control write used deadline %v, want caller deadline %v", actual, expected)
	}
}
