package croc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDestinationLeaseReclaimsRecordWhenCreatedDirectoryMarkerIsMissing(t *testing.T) {
	rootPath := t.TempDir()
	if err := os.Mkdir(filepath.Join(rootPath, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	const token = "0123456789abcdef0123456789abcdef"
	lease, err := newDirectoryLease(root, ".", map[string]bool{"nested": true}, map[string]string{"nested": token})
	if err != nil {
		t.Fatal(err)
	}
	reservationName := lease.name
	if err := lease.file.Close(); err != nil {
		t.Fatal(err)
	}

	occupied, err := occupiedDestinations(context.Background(), root, nil, nil)
	if err != nil {
		t.Fatalf("stale reservation could not be reclaimed: %v", err)
	}
	if len(occupied) != 0 {
		t.Fatalf("stale reservation left occupied destinations: %v", occupied)
	}
	if _, err := root.Lstat(reservationName); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale reservation record remains: %v", err)
	}
	info, err := root.Stat("nested")
	if err != nil || !info.IsDir() {
		t.Fatalf("unmarked directory was removed: info=%v err=%v", info, err)
	}
}
