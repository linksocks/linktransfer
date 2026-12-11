package utils

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPathCaseResolverCanonicalizesPerParentDirectory(t *testing.T) {
	rootPath := t.TempDir()
	if err := os.Mkdir(filepath.Join(rootPath, "Sensitive"), 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	resolver := NewPathCaseResolverWithProbe(root, func(_ *os.Root, dir string) (bool, error) {
		return filepath.Clean(dir) == "Sensitive", nil
	})

	insensitiveA, err := resolver.Canonicalize(filepath.Join("Project", "Readme.txt"))
	if err != nil {
		t.Fatal(err)
	}
	insensitiveB, err := resolver.Canonicalize(filepath.Join("project", "README.TXT"))
	if err != nil {
		t.Fatal(err)
	}
	if insensitiveA != insensitiveB {
		t.Fatalf("case-insensitive paths differ: %q != %q", insensitiveA, insensitiveB)
	}

	sensitiveA, err := resolver.Canonicalize(filepath.Join("Sensitive", "Readme.txt"))
	if err != nil {
		t.Fatal(err)
	}
	sensitiveB, err := resolver.Canonicalize(filepath.Join("Sensitive", "README.TXT"))
	if err != nil {
		t.Fatal(err)
	}
	if sensitiveA == sensitiveB {
		t.Fatalf("case-sensitive paths unexpectedly collide: %q", sensitiveA)
	}
}

func TestPathCaseResolverFindsAllFileConflictGroups(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	resolver := NewPathCaseResolverWithProbe(root, func(_ *os.Root, _ string) (bool, error) {
		return false, nil
	})

	paths := []string{
		filepath.Join("Project", "Readme.txt"),
		filepath.Join("project", "README.TXT"),
		filepath.Join("docs", "Guide.md"),
		filepath.Join("DOCS", "guide.MD"),
		filepath.Join("other", "unique.txt"),
	}
	groups, err := resolver.FindFileConflicts(paths)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]int{{0, 1}, {2, 3}}
	if !reflect.DeepEqual(groups, want) {
		t.Fatalf("conflict groups = %v, want %v", groups, want)
	}
}

func TestPathCaseResolverMapsCaseEquivalentParentDirectories(t *testing.T) {
	rootPath := t.TempDir()
	if err := os.Mkdir(filepath.Join(rootPath, "Sensitive"), 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	resolver := NewPathCaseResolverWithProbe(root, func(_ *os.Root, dir string) (bool, error) {
		return filepath.Clean(dir) == "Sensitive", nil
	})
	paths := []string{
		filepath.Join("Project", "a.txt"),
		filepath.Join("project", "b.txt"),
		filepath.Join("Sensitive", "Readme.txt"),
		filepath.Join("Sensitive", "README.TXT"),
	}
	mapped, err := resolver.MapPaths(paths)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join("Project", "a.txt"),
		filepath.Join("Project", "b.txt"),
		filepath.Join("Sensitive", "Readme.txt"),
		filepath.Join("Sensitive", "README.TXT"),
	}
	if !reflect.DeepEqual(mapped, want) {
		t.Fatalf("mapped paths = %v, want %v", mapped, want)
	}
}

func TestPathCaseResolverProbePreservesDirectoryModificationTime(t *testing.T) {
	rootPath := t.TempDir()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	before, err := root.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	resolver := NewPathCaseResolver(root)
	if _, err := resolver.IsCaseSensitive("."); err != nil {
		t.Fatal(err)
	}
	after, err := root.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("case-sensitivity probe changed directory mtime: before=%v after=%v", before.ModTime(), after.ModTime())
	}
}
func TestPathCaseResolverProbeMatchesActualDirectoryBehavior(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	name := ".lt-case-check-a1b2c3"
	upper := strings.ToUpper(name)
	first, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, secondErr := root.OpenFile(upper, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	wantSensitive := secondErr == nil
	if secondErr == nil {
		if err := second.Close(); err != nil {
			t.Fatal(err)
		}
		if err := root.Remove(upper); err != nil {
			t.Fatal(err)
		}
	} else if !os.IsExist(secondErr) {
		t.Fatal(secondErr)
	}
	if err := root.Remove(name); err != nil {
		t.Fatal(err)
	}
	got, err := NewPathCaseResolver(root).IsCaseSensitive(".")
	if err != nil {
		t.Fatal(err)
	}
	if got != wantSensitive {
		t.Fatalf("case-sensitivity probe = %v, actual directory behavior = %v", got, wantSensitive)
	}
}
