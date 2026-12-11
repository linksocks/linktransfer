package croc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDestinationGroupsAreOrderedParentFirstRegardlessOfCase(t *testing.T) {
	groups := []destinationGroup{
		{key: "A/NESTED", parent: "A/nested"},
		{key: "A", parent: "a"},
		{key: ".", parent: "."},
	}
	sortDestinationGroups(groups)
	want := []string{".", "a", "A/nested"}
	for i := range want {
		if groups[i].parent != want[i] {
			t.Fatalf("group %d parent = %q, want %q", i, groups[i].parent, want[i])
		}
	}
}

func TestDestinationLeaseKeepsDirectoryReservedByActiveEmptyFolderTransfer(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	first := &destinationLease{}
	second := &destinationLease{}
	if err := first.reserve(context.Background(), []string{filepath.Join("project", "file.txt")}, nil); err != nil {
		t.Fatal(err)
	}
	if err := second.reserve(context.Background(), nil, []string{"project"}); err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	second.commit()
	if err := first.Close(); err != nil {
		_ = second.Close()
		t.Fatal(err)
	}
	if info, err := os.Stat("project"); err != nil || !info.IsDir() {
		_ = second.Close()
		t.Fatalf("first transfer removed a directory reserved by the second transfer: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat("project"); err != nil || !info.IsDir() {
		t.Fatalf("committed empty folder was not preserved: %v", err)
	}
}
