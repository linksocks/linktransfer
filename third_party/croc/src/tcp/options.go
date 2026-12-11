package tcp

import (
	"fmt"
	"time"
)

// TODO: maybe export from logger library?
var availableLogLevels = []string{"info", "error", "warn", "debug", "trace"}

type serverOptsFunc func(s *server) error

func WithBanner(banner ...string) serverOptsFunc {
	return func(s *server) error {
		if len(banner) > 0 {
			s.banner = banner[0]
		}
		return nil
	}
}

func WithLogLevel(level string) serverOptsFunc {
	return func(s *server) error {
		if !containsSlice(availableLogLevels, level) {
			return fmt.Errorf("invalid log level specified: %s", level)
		}
		s.debugLevel = level
		return nil
	}
}

func WithRoomCleanupInterval(interval time.Duration) serverOptsFunc {
	return func(s *server) error {
		if interval <= 0 {
			return fmt.Errorf("room cleanup interval must be greater than zero")
		}
		s.roomCleanupInterval = interval
		return nil
	}
}

func WithRoomTTL(ttl time.Duration) serverOptsFunc {
	return func(s *server) error {
		if ttl <= 0 {
			return fmt.Errorf("room TTL must be greater than zero")
		}
		s.roomTTL = ttl
		return nil
	}
}
func WithHandshakeTimeout(timeout time.Duration) serverOptsFunc {
	return func(s *server) error {
		if timeout <= 0 {
			return fmt.Errorf("handshake timeout must be greater than zero")
		}
		s.handshakeTimeout = timeout
		return nil
	}
}

func WithMaxConcurrentHandshakes(limit int) serverOptsFunc {
	return func(s *server) error {
		if limit <= 0 || limit > maxAllowedConcurrentHandshakes {
			return fmt.Errorf("maximum concurrent handshakes must be between 1 and %d", maxAllowedConcurrentHandshakes)
		}
		s.maxConcurrentHandshakes = limit
		return nil
	}
}

func containsSlice(s []string, e string) bool {
	for _, ss := range s {
		if e == ss {
			return true
		}
	}
	return false
}
