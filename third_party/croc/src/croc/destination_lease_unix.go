//go:build unix

package croc

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func tryReservationFileLock(file *os.File) (bool, error) {
	for {
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, unix.EINTR):
			continue
		case errors.Is(err, unix.EWOULDBLOCK), errors.Is(err, unix.EAGAIN):
			return false, nil
		default:
			return false, err
		}
	}
}

// Lock the parent directory inode itself so different bind mounts coordinate.
func lockReservationDirectory(ctx context.Context, dir *os.Root) (func() error, error) {
	file, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	if err := waitReservationLock(ctx, file); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file.Close, nil
}
