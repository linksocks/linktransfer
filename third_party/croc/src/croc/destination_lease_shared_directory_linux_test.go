//go:build linux

package croc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestDestinationLeaseAllowsNestedReservationInWritableSharedDirectory(t *testing.T) {
	directory := os.TempDir()
	info, err := os.Stat(directory)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid == uint32(os.Geteuid()) || info.Mode().Perm()&0o002 == 0 {
		t.Skip("temporary directory is not writable by a non-owner")
	}

	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf(".lt-shared-reservation-%d", os.Getpid())
	if _, err := root.Lstat(name); err == nil {
		root.Close()
		t.Skipf("test destination already exists: %s", name)
	} else if !os.IsNotExist(err) {
		root.Close()
		t.Fatal(err)
	}

	lease := &destinationLease{
		root:        root,
		directories: make(map[string]*directoryLease),
		created:     make(map[string]createdDestinationDirectory),
		preserve:    make(map[string]bool),
		caseProbe: func(_ *os.Root, _ string) (bool, error) {
			return true, nil
		},
	}
	if err := lease.reserve(context.Background(), []string{filepath.Join(name, "file.txt")}, nil); err != nil {
		_ = lease.Close()
		t.Fatalf("reserve nested destination in shared directory: %v", err)
	}
	if err := lease.Close(); err != nil {
		t.Fatalf("release nested destination in shared directory: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(directory, name)); !os.IsNotExist(err) {
		t.Fatalf("uncommitted destination directory was not rolled back: %v", err)
	}
}
