package croc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDestinationLease(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	t.Chdir(root)
	first := &destinationLease{}
	second := &destinationLease{}
	defer first.Close()
	defer second.Close()
	file := filepath.Join("data", "a.txt")
	if err := first.reserve(ctx, []string{file}, nil); err != nil {
		t.Fatal(err)
	}
	for _, conflict := range []struct {
		files, folders []string
	}{
		{[]string{file}, nil},
		{nil, []string{file}},
		{[]string{"data"}, nil},
		{[]string{filepath.Join(file, "nested.txt")}, nil},
	} {
		if err := second.reserve(ctx, conflict.files, conflict.folders); err == nil || !strings.Contains(err.Error(), "another transfer") {
			t.Fatalf("conflicting reservation accepted: %v (%v)", conflict, err)
		}
	}
	if err := second.reserve(ctx, []string{filepath.Join("data", "b.txt")}, []string{"data"}); err != nil {
		t.Fatalf("disjoint reservation failed: %v", err)
	}
	if err := first.reserve(ctx, []string{file}, nil); err != nil {
		t.Fatalf("same-task reservation failed: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := second.reserve(ctx, []string{file}, nil); err != nil {
		t.Fatalf("released destination remained reserved: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, filepath.Join(root, "data")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if isReservationName(entry.Name()) {
				t.Fatalf("reservation record remains: %s", entry.Name())
			}
		}
	}
}

func TestDestinationLeaseReclaimsAbandonedRecord(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	t.Chdir(root)
	first := &destinationLease{}
	if err := first.reserve(ctx, []string{"file.txt"}, nil); err != nil {
		t.Fatal(err)
	}
	old := first.directories["."]
	if err := old.file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := first.root.Close(); err != nil {
		t.Fatal(err)
	}
	second := &destinationLease{}
	defer second.Close()
	if err := second.reserve(ctx, []string{"file.txt"}, nil); err != nil {
		t.Fatalf("abandoned reservation was not reclaimed: %v", err)
	}
	if _, err := os.Lstat(old.name); !os.IsNotExist(err) {
		t.Errorf("abandoned record remains: %s (%v)", old.name, err)
	}
}

func TestDestinationLeaseDoesNotRemoveUserFiles(t *testing.T) {
	ctx := context.Background()
	t.Chdir(t.TempDir())
	name := reservationPrefix + "user-data" + reservationSuffix
	if err := os.WriteFile(name, []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	lease := &destinationLease{}
	if err := lease.reserve(ctx, []string{"file.txt"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := lease.reserve(ctx, []string{name}, nil); err == nil {
		t.Fatal("reserved internal name accepted")
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(name); err != nil || string(data) != "user data" {
		t.Fatalf("user file modified: %q (%v)", data, err)
	}
	after, err := os.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(info.ModTime()) {
		t.Fatalf("reservation changed directory metadata: %v -> %v", info.ModTime(), after.ModTime())
	}
}

func TestDestinationLeaseConflictRollsBackNewDirectories(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	ctx := context.Background()
	first := &destinationLease{}
	second := &destinationLease{}
	defer first.Close()
	defer second.Close()
	if err := first.reserve(ctx, []string{"zzz/conflict.txt"}, nil); err != nil {
		t.Fatal(err)
	}
	err := second.reserve(ctx, []string{"aaa/newdir/file.txt", "zzz/conflict.txt"}, nil)
	if err == nil || !strings.Contains(err.Error(), "another transfer") {
		t.Fatalf("expected destination conflict, got %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"aaa", filepath.Join("aaa", "newdir")} {
		if info, err := os.Stat(name); err == nil && info.IsDir() {
			t.Errorf("rejected transfer left a directory behind: %s", name)
		} else if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

func TestDestinationLeaseCommitPreservesEmptyFolders(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	lease := &destinationLease{}
	if err := lease.reserve(context.Background(), nil, []string{filepath.Join("project", "empty")}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join("project", "empty"), 0755); err != nil {
		t.Fatal(err)
	}
	lease.commit()
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"project", filepath.Join("project", "empty")} {
		info, err := os.Stat(name)
		if err != nil || !info.IsDir() {
			t.Fatalf("committed empty folder was not preserved: %s (%v)", name, err)
		}
	}
}

func TestDestinationLeaseRollbackKeepsDirectoriesWithUserFiles(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	lease := &destinationLease{}
	if err := lease.reserve(context.Background(), []string{filepath.Join("project", "file.txt")}, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("project", "user.txt"), []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join("project", "user.txt")); err != nil || string(data) != "user data" {
		t.Fatalf("user file was removed: %q (%v)", data, err)
	}
	if info, err := os.Stat("project"); err != nil || !info.IsDir() {
		t.Fatalf("directory containing user data was removed: %v", err)
	}
}
