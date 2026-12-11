package utils

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestUnzipRejectsArchiveEntryCountAboveConfiguredLimit(t *testing.T) {
	base := t.TempDir()
	archivePath := filepath.Join(base, "many-entries.zip")
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for _, name := range []string{"one.txt", "two.txt", "three.txt"} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	destination := filepath.Join(base, "output")
	limits := ArchiveExtractionLimits{MaxFileBytes: 16, MaxTotalBytes: 32, MaxEntries: 2}
	err = UnzipDirectoryWithPathConflictsAndLimits(context.Background(), destination, archivePath, io.Discard, true, false, nil, nil, nil, limits)
	if !errors.Is(err, errArchiveEntryCountLimit) {
		t.Fatalf("entry count error = %v, want errArchiveEntryCountLimit", err)
	}
	if _, statErr := os.Stat(destination); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("destination was created before rejecting archive entry count: %v", statErr)
	}
}
