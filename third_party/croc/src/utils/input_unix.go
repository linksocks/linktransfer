//go:build unix

package utils

import (
	"context"
	"os"

	"golang.org/x/sys/unix"
)

func readInputFile(ctx context.Context, file *os.File) (string, error) {
	if ctx.Done() == nil {
		return readInputLine(ctx, file.Read)
	}
	fd := []unix.PollFd{{Fd: int32(file.Fd()), Events: unix.POLLIN}}
	return readInputLine(ctx, func(p []byte) (int, error) {
		for {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			n, err := unix.Poll(fd, 100)
			if err == unix.EINTR {
				continue
			}
			if err != nil {
				return 0, err
			}
			if n == 0 {
				continue
			}
			if fd[0].Revents&unix.POLLNVAL != 0 {
				return 0, unix.EBADF
			}
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			return file.Read(p)
		}
	})
}
