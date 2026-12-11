package utils

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestPathCaseResolverCanonicalizesUnicodeNormalization(t *testing.T) {
	tests := []struct {
		name                     string
		caseSensitive            bool
		normalizationInsensitive bool
		paths                    []string
		wantConflict             bool
	}{
		{
			name:                     "case-sensitive-normalization-insensitive",
			caseSensitive:            true,
			normalizationInsensitive: true,
			paths:                    []string{"caf\u00e9/Report.txt", "cafe\u0301/Report.txt"},
			wantConflict:             true,
		},
		{
			name:                     "case-insensitive-normalization-insensitive",
			caseSensitive:            false,
			normalizationInsensitive: true,
			paths:                    []string{"CAF\u00c9/REPORT.txt", "cafe\u0301/report.txt"},
			wantConflict:             true,
		},
		{
			name:          "case-insensitive-normalization-sensitive",
			caseSensitive: false,
			paths:         []string{"CAF\u00c9.txt", "cafe\u0301.txt"},
		},
		{
			name:          "normalization-sensitive",
			caseSensitive: true,
			paths:         []string{"caf\u00e9.txt", "cafe\u0301.txt"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()

			resolver := newPathCaseResolverWithProbes(
				root,
				func(_ *os.Root, _ string) (bool, error) { return test.caseSensitive, nil },
				func(_ *os.Root, _ string) (bool, error) { return test.normalizationInsensitive, nil },
			)
			first, err := resolver.Canonicalize(test.paths[0])
			if err != nil {
				t.Fatal(err)
			}
			second, err := resolver.Canonicalize(test.paths[1])
			if err != nil {
				t.Fatal(err)
			}
			groups, err := resolver.FindFileConflicts(test.paths)
			if err != nil {
				t.Fatal(err)
			}
			mapped, err := resolver.MapPaths(test.paths)
			if err != nil {
				t.Fatal(err)
			}

			if test.wantConflict {
				if first != second {
					t.Fatalf("canonical paths differ: %q != %q", first, second)
				}
				if want := [][]int{{0, 1}}; !reflect.DeepEqual(groups, want) {
					t.Fatalf("conflict groups = %v, want %v", groups, want)
				}
				if mapped[0] != mapped[1] {
					t.Fatalf("mapped paths differ: %q != %q", mapped[0], mapped[1])
				}
				return
			}

			if first == second || len(groups) != 0 || mapped[0] == mapped[1] {
				t.Fatalf("normalization-sensitive paths were merged: keys=%q/%q groups=%v mapped=%v", first, second, groups, mapped)
			}
		})
	}
}

func TestUnzipDirectoryResolvesUnicodeNormalizationConflict(t *testing.T) {
	base := t.TempDir()
	archivePath := filepath.Join(base, "unicode.zip")
	archiveFile, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(archiveFile)
	for _, entry := range []struct {
		name    string
		content string
	}{
		{name: "caf\u00e9.txt", content: "first"},
		{name: "cafe\u0301.txt", content: "second"},
	} {
		file, err := writer.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, entry.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := archiveFile.Close(); err != nil {
		t.Fatal(err)
	}

	destination := filepath.Join(base, "output")
	var gotConflicts [][]int
	err = unzipDirectoryWithPathConflicts(
		context.Background(), destination, archivePath, io.Discard, false, false,
		nil, nil,
		func(_ []string, conflicts [][]int, _ *PathCaseResolver) (map[int]string, map[int]bool, error) {
			gotConflicts = conflicts
			return nil, map[int]bool{1: true}, nil
		},
		func(_ *os.Root, _ string) (bool, error) { return true, nil },
		func(_ *os.Root, _ string) (bool, error) { return true, nil },
		DefaultArchiveExtractionLimits(), nil, nil,
	)
	if err != nil {
		t.Fatalf("UnzipDirectoryWithPathConflicts() error = %v", err)
	}
	if want := [][]int{{0, 1}}; !reflect.DeepEqual(gotConflicts, want) {
		t.Fatalf("ZIP conflict groups = %v, want %v", gotConflicts, want)
	}
	data, err := os.ReadFile(filepath.Join(destination, "caf\u00e9.txt"))
	if err != nil || string(data) != "first" {
		t.Fatalf("first normalized entry = %q, %v; want %q", data, err, "first")
	}
	if _, err := os.Lstat(filepath.Join(destination, "cafe\u0301.txt")); !os.IsNotExist(err) {
		t.Fatalf("conflicting ZIP entry was extracted: %v", err)
	}
}

func TestRestoreDirectoryModTimeReturnsNonPermissionErrors(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := RestoreDirectoryModTime(root, "missing", time.Now()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("RestoreDirectoryModTime() error = %v, want os.ErrNotExist", err)
	}
}

func TestPathCaseResolverNormalizationProbeMatchesActualDirectoryBehavior(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	prefix := ".lt-normalization-check-a1b2c3"
	composedName := prefix + "\u00e9"
	decomposedName := prefix + "e\u0301"
	first, err := root.OpenFile(composedName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, secondErr := root.OpenFile(decomposedName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	wantInsensitive := errors.Is(secondErr, os.ErrExist)
	if secondErr == nil {
		if err := second.Close(); err != nil {
			t.Fatal(err)
		}
		if err := root.Remove(decomposedName); err != nil {
			t.Fatal(err)
		}
	} else if !wantInsensitive {
		t.Fatal(secondErr)
	}
	if err := root.Remove(composedName); err != nil {
		t.Fatal(err)
	}

	gotInsensitive, err := NewPathCaseResolver(root).IsNormalizationInsensitive(".")
	if err != nil {
		t.Fatal(err)
	}
	if gotInsensitive != wantInsensitive {
		t.Fatalf("normalization probe = %v, actual directory behavior = %v", gotInsensitive, wantInsensitive)
	}
}
