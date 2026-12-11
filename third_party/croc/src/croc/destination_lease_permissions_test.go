package croc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDestinationLeaseMetadataIsReadableByOtherUsers(t *testing.T) {
	t.Chdir(t.TempDir())
	lease := &destinationLease{}
	if err := lease.reserve(context.Background(), []string{filepath.Join("project", "file.txt")}, nil); err != nil {
		t.Fatal(err)
	}
	defer lease.Close()

	rootLease := lease.directories["."]
	if rootLease == nil {
		t.Fatal("root destination reservation was not created")
	}
	info, err := rootLease.file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o044 != 0o044 {
		t.Fatalf("reservation permissions = %04o, want readable by other users", info.Mode().Perm())
	}

	reader, err := os.Open(rootLease.name)
	if err != nil {
		t.Fatalf("open reservation read-only: %v", err)
	}
	records, recognized, err := readReservation(reader)
	if err != nil {
		reader.Close()
		t.Fatal(err)
	}
	if !recognized || len(records) == 0 {
		reader.Close()
		t.Fatalf("read-only reservation record = %v, recognized=%v", records, recognized)
	}
	free, err := tryReservationFileLock(reader)
	closeErr := reader.Close()
	if err := errors.Join(err, closeErr); err != nil {
		t.Fatal(err)
	}
	if free {
		t.Fatal("read-only handle acquired a lock held by the active transfer")
	}

	created := lease.created["project"]
	if created.marker == "" {
		t.Fatal("created directory marker was not recorded")
	}
	markerInfo, err := os.Stat(filepath.Join("project", created.marker))
	if err != nil {
		t.Fatal(err)
	}
	if markerInfo.Mode().Perm()&0o044 != 0o044 {
		t.Fatalf("created-directory marker permissions = %04o, want readable by other users", markerInfo.Mode().Perm())
	}
}
