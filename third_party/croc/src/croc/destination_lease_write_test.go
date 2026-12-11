package croc

import (
	"context"
	"os"
	"testing"
)

func TestDirectoryLeaseUpdateKeepsCorruptPayloadRecognizable(t *testing.T) {
	rootPath := t.TempDir()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	lease, err := newDirectoryLease(root, ".", map[string]bool{"first.txt": false}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if lease.file != nil {
			_ = lease.file.Close()
		}
		_ = removeReservation(root, lease.name, lease.info)
	}()

	if err := lease.file.Truncate(int64(1 + len(reservationMagic) + 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := lease.file.Seek(int64(1+len(reservationMagic)), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := lease.file.Write([]byte("[")); err != nil {
		t.Fatal(err)
	}
	_, recognized, readErr := readReservation(lease.file)
	if !recognized || readErr == nil {
		t.Fatalf("partial payload lost its reservation identity: recognized=%v err=%v", recognized, readErr)
	}

	otherRoot, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = occupiedDestinations(context.Background(), otherRoot, nil, nil)
	closeErr := otherRoot.Close()
	if err == nil {
		t.Fatal("another transfer ignored a malformed reservation whose lock was still held")
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}

	if err := writeDirectoryLease(lease.file, map[string]bool{"second.txt": false}, nil); err != nil {
		t.Fatalf("reservation could not be rewritten after an interrupted payload: %v", err)
	}
	records, recognized, err := readReservation(lease.file)
	if err != nil || !recognized || len(records) != 1 || string(records[0].Name) != "second.txt" {
		t.Fatalf("updated reservation is invalid: records=%+v recognized=%v err=%v", records, recognized, err)
	}
}
