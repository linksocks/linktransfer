package croc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDestinationLeaseCleansSharedDirectoryWhenAllTransfersAbort(t *testing.T) {
	t.Chdir(t.TempDir())
	first := &destinationLease{}
	second := &destinationLease{}
	if err := first.reserve(context.Background(), []string{filepath.Join("project", "first.txt")}, nil); err != nil {
		t.Fatal(err)
	}
	if err := second.reserve(context.Background(), []string{filepath.Join("project", "second.txt")}, nil); err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		_ = second.Close()
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("project"); !os.IsNotExist(err) {
		t.Fatalf("shared empty directory remains after every transfer aborted: %v", err)
	}
}
