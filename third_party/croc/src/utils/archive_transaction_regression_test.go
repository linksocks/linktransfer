package utils

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

type archiveCommitRaceWriter struct {
	target  string
	created bool
}

func (w *archiveCommitRaceWriter) Write(p []byte) (int, error) {
	if !w.created && bytes.Contains(p, []byte("\n")) {
		w.created = true
		if err := os.WriteFile(w.target, []byte("racer"), 0600); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func writeArchiveForCommitTest(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		data := entries[name]
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveDirectorySnapshotIgnoresConcurrentChildRemoval(t *testing.T) {
	destination := t.TempDir()
	child := filepath.Join(destination, "temporary.txt")
	if err := os.WriteFile(child, []byte("temporary"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	snapshot, err := snapshotArchiveDirectory(root, ".")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(child); err != nil {
		t.Fatal(err)
	}
	unchanged, err := archiveDirectoryMatchesSnapshot(root, ".", snapshot)
	if err != nil || unchanged {
		t.Fatalf("archiveDirectoryMatchesSnapshot() = (%v, %v), want changed directory without error", unchanged, err)
	}
}

func TestUnzipRollbackRestoresDestinationRootModTime(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	if err := os.Mkdir(destination, 0700); err != nil {
		t.Fatal(err)
	}
	originalTime := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(destination, originalTime, originalTime); err != nil {
		t.Fatal(err)
	}

	archivePath := filepath.Join(base, "corrupt.zip")
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for _, item := range []struct {
		name string
		data string
	}{{"nested/first.txt", "first"}, {"second.txt", "second"}} {
		header := &zip.FileHeader{Name: item.name, Method: zip.Store}
		entry, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, item.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	dataOffset, err := archive.File[1].DataOffset()
	closeErr := archive.Close()
	if err := errors.Join(err, closeErr); err != nil {
		t.Fatal(err)
	}
	corrupt, err := os.OpenFile(archivePath, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	var value [1]byte
	if _, err := corrupt.ReadAt(value[:], dataOffset); err != nil {
		t.Fatal(err)
	}
	value[0] ^= 0xff
	if _, err := corrupt.WriteAt(value[:], dataOffset); err != nil {
		t.Fatal(err)
	}
	if err := corrupt.Close(); err != nil {
		t.Fatal(err)
	}

	err = UnzipDirectoryWithPathConflictsAndLimits(context.Background(), destination, archivePath, io.Discard, true, false, nil, nil, nil, DefaultArchiveExtractionLimits())
	if err == nil {
		t.Fatal("expected the corrupt archive entry to abort extraction")
	}
	if _, err := os.Stat(filepath.Join(destination, "nested")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created directory remained after rollback: %v", err)
	}
	info, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(originalTime) {
		t.Fatalf("destination root modification time = %s, want %s", info.ModTime(), originalTime)
	}
}

func TestUnzipRollsBackEarlierFilesWhenLaterDestinationChanges(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "new-file", true: "overwritten-file"}[existing], func(t *testing.T) {
			base := t.TempDir()
			destination := filepath.Join(base, "output")
			if err := os.Mkdir(destination, 0700); err != nil {
				t.Fatal(err)
			}
			firstPath := filepath.Join(destination, "a.txt")
			if existing {
				if err := os.WriteFile(firstPath, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			archivePath := filepath.Join(base, "input.zip")
			writeArchiveForCommitTest(t, archivePath, map[string]string{"a.txt": "archive-a", "b.txt": "archive-b"})
			writer := &archiveCommitRaceWriter{target: filepath.Join(destination, "b.txt")}
			err := UnzipDirectoryWithPathConflictsAndLimits(context.Background(), destination, archivePath, writer, true, false, nil, nil, nil, DefaultArchiveExtractionLimits())
			if err == nil {
				t.Fatal("expected the second destination to fail after it changed")
			}
			if existing {
				data, readErr := os.ReadFile(firstPath)
				if readErr != nil || string(data) != "original" {
					t.Fatalf("existing file was not restored: %q, %v", data, readErr)
				}
			} else if _, statErr := os.Stat(firstPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("new file from failed transaction remains: %v", statErr)
			}
			second, readErr := os.ReadFile(filepath.Join(destination, "b.txt"))
			if readErr != nil || string(second) != "racer" {
				t.Fatalf("concurrent destination was changed: %q, %v", second, readErr)
			}
			entries, readErr := os.ReadDir(destination)
			if readErr != nil {
				t.Fatal(readErr)
			}
			for _, entry := range entries {
				if IsInternalTransferArtifactName(entry.Name()) {
					t.Errorf("transaction artifact remains after rollback: %s", entry.Name())
				}
			}
		})
	}
}
