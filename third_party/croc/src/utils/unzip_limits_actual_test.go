package utils

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestArchiveBudgetWriterEnforcesActualPerFileAndTotalBytes(t *testing.T) {
	var output bytes.Buffer
	total := int64(0)
	writer := &archiveBudgetWriter{
		writer:     &output,
		path:       "first.bin",
		limits:     ArchiveExtractionLimits{MaxFileBytes: 4, MaxTotalBytes: 6},
		totalBytes: &total,
	}
	if n, err := writer.Write([]byte("1234")); err != nil || n != 4 {
		t.Fatalf("first write = %d, %v; want 4, nil", n, err)
	}
	if _, err := writer.Write([]byte("5")); !errors.Is(err, errArchiveEntrySizeLimit) {
		t.Fatalf("per-file overflow error = %v, want errArchiveEntrySizeLimit", err)
	}
	second := &archiveBudgetWriter{
		writer:     &output,
		path:       "second.bin",
		limits:     ArchiveExtractionLimits{MaxFileBytes: 4, MaxTotalBytes: 6},
		totalBytes: &total,
	}
	if _, err := second.Write([]byte("789")); !errors.Is(err, errArchiveTotalSizeLimit) {
		t.Fatalf("total overflow error = %v, want errArchiveTotalSizeLimit", err)
	}
	if output.String() != "1234" || total != 4 {
		t.Fatalf("overflow bytes were written: output=%q total=%d", output.String(), total)
	}
}

func TestUnzipRejectsUnderreportedActualEntrySizeWithoutPublishingEarlierFiles(t *testing.T) {
	base := t.TempDir()
	archivePath := filepath.Join(base, "underreported.zip")
	writeDeclaredSizeZip(t, archivePath, []struct {
		name         string
		data         []byte
		declaredSize uint64
	}{
		{name: "first.txt", data: []byte("first"), declaredSize: uint64(len("first"))},
		{name: "second.txt", data: []byte("payload larger than the declared size"), declaredSize: 1},
	})
	destination := filepath.Join(base, "output")
	limits := ArchiveExtractionLimits{MaxFileBytes: 16, MaxTotalBytes: 32}
	err := UnzipDirectoryWithPathConflictsAndLimits(context.Background(), destination, archivePath, io.Discard, true, false, nil, nil, nil, limits)
	if err == nil {
		t.Fatal("underreported archive entry was accepted")
	}
	for _, name := range []string{"first.txt", "second.txt"} {
		if _, statErr := os.Stat(filepath.Join(destination, name)); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("partial archive output %s exists after size validation failure: %v", name, statErr)
		}
	}
}

func TestUnzipSizeLimitPreservesExistingDestination(t *testing.T) {
	base := t.TempDir()
	destination := filepath.Join(base, "output")
	if err := os.Mkdir(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(destination, "existing.txt")
	if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(base, "too-large.zip")
	writeDeclaredSizeZip(t, archivePath, []struct {
		name         string
		data         []byte
		declaredSize uint64
	}{
		{name: "existing.txt", declaredSize: 5},
	})
	limits := ArchiveExtractionLimits{MaxFileBytes: 4, MaxTotalBytes: 8}
	err := UnzipDirectoryWithPathConflictsAndLimits(context.Background(), destination, archivePath, io.Discard, true, false, nil, nil, nil, limits)
	if err == nil || !errors.Is(err, errArchiveEntrySizeLimit) {
		t.Fatalf("oversized archive error = %v, want entry size limit", err)
	}
	content, err := os.ReadFile(target)
	if err != nil || string(content) != "original" {
		t.Fatalf("existing destination changed after rejection: %q, %v", content, err)
	}
}
