//go:build linux

package utils

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestPathCaseResolverProbeAllowsWritableDirectoryOwnedByAnotherUser(t *testing.T) {
	directory := os.TempDir()
	info, err := os.Stat(directory)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid == uint32(os.Geteuid()) || info.Mode().Perm()&0o002 == 0 {
		t.Skip("temporary directory is not writable by a non-owner")
	}

	probeFile, err := os.CreateTemp(directory, ".lt-shared-directory-test-")
	if err != nil {
		t.Skipf("temporary directory is not writable: %v", err)
	}
	probePath := probeFile.Name()
	if err := probeFile.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(probePath); err != nil {
		t.Fatal(err)
	}

	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	resolver := NewPathCaseResolver(root)
	if _, err := resolver.FindFileConflicts([]string{"shared-directory-probe.txt"}); err != nil {
		t.Fatalf("path conflict detection failed in a writable shared directory: %v", err)
	}

	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".lt-case-probe-") || strings.HasPrefix(entry.Name(), ".lt-normalization-probe-") {
			t.Errorf("case-sensitivity probe left a temporary entry: %q", entry.Name())
		}
	}
}
