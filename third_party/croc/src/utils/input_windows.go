package utils

import (
	"context"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/windows"
)

var cancelSynchronousIO = windows.NewLazySystemDLL("kernel32.dll").NewProc("CancelSynchronousIo")

func readInputFile(ctx context.Context, file *os.File) (line string, err error) {
	err = withCancelableFileIO(ctx, file, func() error {
		var readErr error
		line, readErr = readInputLine(ctx, file.Read)
		return readErr
	})
	return line, err
}

func withCancelableFileIO(ctx context.Context, file *os.File, work func() error) error {
	if ctx.Done() == nil {
		return work()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cancelSynchronousIO.Find(); err != nil {
		return err
	}

	// Console reads may use synchronous I/O on the calling OS thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	thread, err := windows.OpenThread(windows.THREAD_TERMINATE, false, windows.GetCurrentThreadId())
	if err != nil {
		return err
	}
	defer windows.CloseHandle(thread)
	handle := windows.Handle(file.Fd())
	finished, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-finished:
			return
		case <-ctx.Done():
		}
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-finished:
				return
			default:
			}
			// Cancel synchronous console reads and overlapped redirected input.
			// Retry until the reader has returned to cover the read-start race.
			_, _, _ = cancelSynchronousIO.Call(uintptr(thread))
			_ = windows.CancelIoEx(handle, nil)
			select {
			case <-finished:
				return
			case <-ticker.C:
			}
		}
	}()
	defer func() {
		close(finished)
		<-stopped
	}()
	return work()
}
