package croc

import (
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

func parseUploadLimit(value string) (int64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, fmt.Errorf("upload limit is empty")
	}
	multiplier := int64(1)
	switch value[len(value)-1] {
	case 'k', 'K':
		multiplier = 1 << 10
	case 'm', 'M':
		multiplier = 1 << 20
	case 'g', 'G':
		multiplier = 1 << 30
	}
	if multiplier != 1 {
		value = value[:len(value)-1]
	}
	limit, err := strconv.ParseInt(value, 10, 64)
	if err != nil || limit <= 0 || limit > math.MaxInt64/multiplier {
		return 0, fmt.Errorf("invalid upload limit: expected a positive byte rate with optional k, m or g suffix")
	}
	return limit * multiplier, nil
}

func (c *Client) stderr() io.Writer {
	if c.Options.Quiet {
		return io.Discard
	}
	return os.Stderr
}

// Keep the data channel active during intentional rate-limiter waits.
func (c *Client) waitForUploadBudget(channel, size int) error {
	ctx := c.stop.ctx
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now()
	reservation := c.limiter.ReserveN(now, size)
	if !reservation.OK() {
		return fmt.Errorf("upload limit cannot reserve %d bytes", size)
	}
	delay := reservation.DelayFrom(now)
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	interval := min(5*time.Second, c.stop.getIdleTimeout()/3)
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-timer.C:
			return nil
		case <-ctx.Done():
			reservation.Cancel()
			return ctx.Err()
		case <-ticker.C:
			if channel+1 >= len(c.conn) || c.conn[channel+1] == nil {
				reservation.Cancel()
				return fmt.Errorf("data channel is not connected")
			}
			if err := c.conn[channel+1].Send([]byte{1}); err != nil {
				reservation.Cancel()
				return err
			}
			c.stop.touch()
		}
	}
}
