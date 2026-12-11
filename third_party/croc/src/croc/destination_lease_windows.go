package croc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"

	"golang.org/x/sys/windows"
)

func tryReservationFileLock(file *os.File) (bool, error) {
	err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, windows.ERROR_LOCK_VIOLATION), errors.Is(err, windows.ERROR_IO_PENDING):
		return false, nil
	default:
		return false, err
	}
}

// Windows does not support advisory locks on directories. Coordinate the
// short record update with a mutex named by the directory's volume/file ID.
func lockReservationDirectory(ctx context.Context, dir *os.Root) (func() error, error) {
	file, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	err = errors.Join(windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info), file.Close())
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(fmt.Sprintf("Global\\Linktransfer-Directory-%08x-%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow))
	if err != nil {
		return nil, err
	}
	mutex, err := windows.CreateMutex(nil, false, name)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, err
	}
	runtime.LockOSThread()
	fail := func(err error) (func() error, error) {
		err = errors.Join(err, windows.CloseHandle(mutex))
		runtime.UnlockOSThread()
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		status, err := windows.WaitForSingleObject(mutex, 25)
		if err != nil {
			return fail(err)
		}
		switch status {
		case windows.WAIT_OBJECT_0, windows.WAIT_ABANDONED:
			return func() error {
				defer runtime.UnlockOSThread()
				return errors.Join(windows.ReleaseMutex(mutex), windows.CloseHandle(mutex))
			}, nil
		case uint32(windows.WAIT_TIMEOUT):
			continue
		default:
			return fail(fmt.Errorf("destination mutex wait failed: %d", status))
		}
	}
}
