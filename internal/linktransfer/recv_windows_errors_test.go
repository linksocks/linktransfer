package linktransfer

import (
	"errors"
	"net"
	"os"
	"syscall"
	"testing"
)

func TestWindowsPeerDisconnectErrorsRemainRetryable(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{name: "connection reset", err: syscall.Errno(10054)},
		{name: "connection aborted", err: syscall.Errno(10053)},
		{name: "wrapped connection reset", err: &net.OpError{Op: "read", Net: "tcp", Err: &os.SyscallError{Syscall: "recv", Err: syscall.Errno(10054)}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if !isPeerGoneError(tc.err) {
				t.Fatalf("isPeerGoneError(%v) = false, want true", tc.err)
			}
			if isPermanentTransferError(tc.err) {
				t.Fatalf("isPermanentTransferError(%v) = true, want false", tc.err)
			}
			if !transferSessionActive(false, 0, tc.err) {
				t.Fatalf("transferSessionActive(%v) = false, want true", tc.err)
			}
		})
	}
}

func TestWindowsPeerDisconnectIsNotConfusedWithOtherSyscallErrors(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.Errno(5), syscall.Errno(10061), syscall.Errno(10060)} {
		if isPeerGoneError(errno) {
			t.Errorf("isPeerGoneError(%v) = true, want false", errno)
		}
	}
	if isPeerGoneError(errors.New("permission denied")) {
		t.Fatal("permission error was classified as a peer disconnect")
	}
}
