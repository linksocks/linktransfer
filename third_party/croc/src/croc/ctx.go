// ctx.go
package croc

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/linksocks/linktransfer/third_party/croc/src/log"
	"github.com/linksocks/linktransfer/third_party/croc/src/message"
	"github.com/linksocks/linktransfer/third_party/croc/src/tcp"
	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

// stop manages graceful shutdown
type stop struct {
	ctx               context.Context
	cancel            context.CancelFunc
	cancelOnce        sync.Once
	stopChan          chan struct{} // peer discovery
	run               func(debugLevel string, host string, port string, password string, banner ...string) (err error)
	hash              func(fname string, algorithm string, showProgress ...bool) (hash256 []byte, err error)
	hashRoot          func(root *os.Root, name, algorithm string, showProgress ...bool) ([]byte, error)
	gui               bool
	lastActivityNanos atomic.Int64
	idleTimeout       atomic.Int64
	idleActive        atomic.Bool
	idleStarted       atomic.Bool
}

// newStop creates a new stop manager instance
func newStop(ctx context.Context) *stop {
	s := &stop{
		stopChan: make(chan struct{}),
		run:      tcp.Run,
		hash:     utils.HashFile,
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.hashRoot = func(root *os.Root, name, algorithm string, showProgress ...bool) ([]byte, error) {
		return utils.HashRootFileCtx(s.ctx, root, name, algorithm)
	}
	s.setIdleTimeout(60 * time.Second)
	s.touch()

	return s
}

func (s *stop) setIdleTimeout(d time.Duration) {
	s.idleTimeout.Store(int64(d))
}

func (s *stop) getIdleTimeout() time.Duration {
	return time.Duration(s.idleTimeout.Load())
}

func (s *stop) touch() {
	s.lastActivityNanos.Store(time.Now().UnixNano())
}

func (s *stop) setIdleActive(active bool) {
	if active {
		s.touch()
	}
	s.idleActive.Store(active)
}

func (s *stop) startIdleMonitor(onIdle func(time.Duration)) {
	if !s.idleStarted.CompareAndSwap(false, true) {
		return
	}

	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				if !s.idleActive.Load() {
					continue
				}
				lastActivity := time.Unix(0, s.lastActivityNanos.Load())
				idleFor := time.Since(lastActivity)
				if idleFor >= s.getIdleTimeout() {
					onIdle(idleFor)
					return
				}
			}
		}
	}()
}

func (s *stop) done() {
	<-s.ctx.Done()
	time.Sleep(time.Millisecond)
	close(s.stopChan)
	log.Trace("croc done")
}

func waitForParentContextShutdown(ctx context.Context, stop <-chan struct{}, onCancel func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
	case <-stop:
		if ctx.Err() == nil {
			return
		}
	}
	if onCancel != nil {
		onCancel()
	}
}

// NewCtx creates a client with context support
func NewCtx(ctx context.Context, ops Options) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Create a regular c
	c, err := New(ops)
	if err != nil {
		return nil, err
	}
	c.stop = newStop(ctx)
	c.stop.gui = true
	c.stop.run = func(debugLevel string, host string, port string, password string, banner ...string) (err error) {
		return tcp.RunCtx(c.stop.ctx, debugLevel, host, port, password, banner...)
	}
	c.stop.hash = func(fname string, algorithm string, showProgress ...bool) (hash256 []byte, err error) {
		return utils.HashFileCtx(c.stop.ctx, fname, algorithm, showProgress...)
	}

	go waitForParentContextShutdown(ctx, c.stopChan, func() {
		log.Trace("parent context canceled")
		c.SendError()
		c.closeConnections()
	})

	return c, nil
}

func (s *stop) hashRootFile(root *os.Root, name, algorithm string, showProgress ...bool) ([]byte, error) {
	if s != nil && s.hashRoot != nil {
		return s.hashRoot(root, name, algorithm, showProgress...)
	}
	ctx := context.Background()
	if s != nil && s.ctx != nil {
		ctx = s.ctx
	}
	return utils.HashRootFileCtx(ctx, root, name, algorithm)
}

// ctxErr checks whether it is necessary to interrupt my loops and goroutines
func (s *stop) ctxErr() error {
	select {
	case <-s.ctx.Done():
		return s.ctx.Err()
	default:
		return nil
	}
}

// Cancel initiates interruption of my loops and goroutines
func (s *stop) Cancel() {
	log.Trace("croc Cancel")
	s.cancelOnce.Do(func() {
		if s.cancel != nil {
			s.cancel()
		}
	})
}

// SendError tells the peer to interrupt their loops and goroutines
func (c *Client) SendError() {
	err := c.transferError()
	if err == nil {
		return
	}
	message := err.Error()
	if safeMessage, ok := peerFileOperationMessage(err); ok {
		message = safeMessage
	}
	c.SendErrorMessage(message)
}

func (c *Client) SendErrorMessage(msg string) {
	if c.Key != nil && len(c.conn) > 0 && c.conn[0] != nil {
		// Prefer the locked control sender when available.
		if c.controlMu != nil {
			_ = c.sendControl(message.Message{
				Type:    message.TypeError,
				Message: msg,
			})
		} else {
			message.Send(c.conn[0], c.Key, message.Message{
				Type:    message.TypeError,
				Message: msg,
			})
		}
		time.Sleep(time.Millisecond)
	}
}

func (c *Client) closeConnections() {
	for _, conn := range c.conn {
		if conn != nil {
			conn.Close()
		}
	}
}

func (c *Client) recordTransferError(err error) bool {
	if err == nil || c.mutex == nil {
		return false
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.transferErr != nil {
		return false
	}
	c.transferErr = err
	return true
}

func (c *Client) transferError() error {
	if c.mutex == nil {
		return nil
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.transferErr
}

func (c *Client) abortTransferWithError(err error) {
	if !c.recordTransferError(err) {
		return
	}
	c.abortTransfer("local file operation failed: %v", err)
}

func (c *Client) abortTransferWithProtocolError(err error) {
	if !c.recordTransferError(err) {
		return
	}
	c.abortTransfer("%v", err)
}

func (c *Client) abortTransfer(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	peerMessage := msg
	for _, arg := range args {
		if err, ok := arg.(error); ok {
			if safeMessage, ok := peerFileOperationMessage(err); ok {
				peerMessage = safeMessage
				break
			}
		}
	}
	if !c.Options.SilenceInstructions {
		log.Error(msg)
	}
	c.stop.Cancel()
	c.SendErrorMessage(peerMessage)
	c.closeConnections()
}
