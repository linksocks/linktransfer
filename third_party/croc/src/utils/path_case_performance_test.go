package utils

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathCaseResolverCachesProbeForMissingParentDirectories(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	caseProbes := 0
	normalizationProbes := 0
	resolver := newPathCaseResolverWithProbes(
		root,
		func(_ *os.Root, _ string) (bool, error) {
			caseProbes++
			return true, nil
		},
		func(_ *os.Root, _ string) (bool, error) {
			normalizationProbes++
			return false, nil
		},
	)
	parts := make([]string, 0, 101)
	for i := 0; i < 100; i++ {
		parts = append(parts, fmt.Sprintf("dir-%03d", i))
	}
	parts = append(parts, "file.txt")
	if _, err := resolver.Canonicalize(filepath.Join(parts...)); err != nil {
		t.Fatal(err)
	}
	if caseProbes != 1 || normalizationProbes != 1 {
		t.Fatalf("filesystem probes = case:%d normalization:%d, want one each", caseProbes, normalizationProbes)
	}
}

func TestPathCaseResolverRejectsExcessivePathDepthBeforeProbing(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	probes := 0
	resolver := newPathCaseResolverWithProbes(
		root,
		func(_ *os.Root, _ string) (bool, error) { probes++; return true, nil },
		func(_ *os.Root, _ string) (bool, error) { probes++; return false, nil },
	)
	name := strings.Repeat("d/", 128) + "file.txt"
	if _, err := resolver.Canonicalize(name); err == nil {
		t.Fatal("excessively deep path was accepted")
	}
	if probes != 0 {
		t.Fatalf("filesystem was probed %d times before rejecting the path", probes)
	}
}

func TestPathProbeArtifactsAreReservedNames(t *testing.T) {
	for _, name := range []string{".lt-case-probe-abandoned", ".lt-normalization-probe-abandoned"} {
		if !IsInternalTransferArtifactName(name) {
			t.Errorf("path probe artifact is not recognized: %s", name)
		}
		if err := ValidFileName(name); err == nil {
			t.Errorf("path probe artifact name was accepted: %s", name)
		}
	}
}
