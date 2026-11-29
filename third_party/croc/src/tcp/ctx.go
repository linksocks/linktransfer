// ctx.go
package tcp

import (
	"context"
	"errors"
	"net"
	"sync"

	log "github.com/linksocks/linktransfer/third_party/croc/src/log"
)

// stop manages graceful shutdown of the TCP server
type stop struct {
	ctx        context.Context
	cancel     context.CancelFunc
	cancelOnce sync.Once
	serverMu   sync.RWMutex
	server     net.Listener
	wg         sync.WaitGroup
	gui        bool
}

// newStop creates a new stop manager
func newStop(ctx context.Context) *stop {
	s := &stop{}
	if ctx == nil {
		ctx = context.Background()
	}
	s.ctx, s.cancel = context.WithCancel(ctx)

	return s
}

func (s *stop) Cancel() {
	log.Trace("tcp Cancel")
	s.cancelOnce.Do(func() {
		if s.cancel != nil {
			s.cancel()
		}
	})
}

func (s *stop) setServer(server net.Listener) {
	s.serverMu.Lock()
	s.server = server
	canceled := s.ctx.Err() != nil
	s.serverMu.Unlock()
	if canceled {
		_ = server.Close()
	}
}

func (s *stop) getServer() net.Listener {
	s.serverMu.RLock()
	defer s.serverMu.RUnlock()
	return s.server
}
func RunCtx(ctx context.Context, debugLevel, host, port, password string, banner ...string) error {
	return RunWithOptionsAsync(host, port, password, WithBanner(banner...), WithLogLevel(debugLevel), WithCtx(ctx))
}

// RunListenerCtx serves an already-bound TCP listener and closes it on shutdown.
func RunListenerCtx(ctx context.Context, debugLevel string, listener net.Listener, password string, banner ...string) error {
	defer listener.Close()
	return RunWithOptionsAsync("", "", password, WithBanner(banner...), WithLogLevel(debugLevel), WithCtx(ctx), func(s *server) error {
		s.stop.setServer(listener)
		return nil
	})
}

func WithCtx(ctx context.Context) serverOptsFunc {
	return func(s *server) error {
		s.stop.Cancel()
		s.stop = newStop(ctx)
		s.stop.gui = true
		return nil
	}
}

// Ignore context cancellation error
func Ignore(err error) error {
	if err != nil && (errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		// ignore Listener closed during cancellation
		// strings.Contains(err.Error(), "use of closed network connection") ||
		errors.Is(err, net.ErrClosed)) {
		log.Tracef("ignored: %v", err)
		return nil
	}
	return err
}
