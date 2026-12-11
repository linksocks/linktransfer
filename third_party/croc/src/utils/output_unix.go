//go:build unix

package utils

import (
	"context"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

type fileContextWriter struct {
	ctx context.Context
	fd  int
}

func (w fileContextWriter) Write(data []byte) (int, error) {
	total := 0
	poll := []unix.PollFd{{Fd: int32(w.fd), Events: unix.POLLOUT}}
	for total < len(data) {
		if err := w.ctx.Err(); err != nil {
			return total, err
		}
		n, err := unix.Write(w.fd, data[total:])
		if n > 0 {
			total += n
		}
		if err == unix.EINTR {
			continue
		}
		if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
			if _, err := unix.Poll(poll, 100); err != nil && err != unix.EINTR {
				return total, err
			}
			continue
		}
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

func CopyToFileContext(ctx context.Context, dst *os.File, src io.Reader) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	fd := int(dst.Fd())
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		return err
	}
	defer func() {
		_, restoreErr := unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags)
		err = errors.Join(err, restoreErr)
	}()
	_, err = io.Copy(fileContextWriter{ctx: ctx, fd: fd}, contextReader{ctx: ctx, Reader: src})
	return err
}
