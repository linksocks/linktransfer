package utils

import (
	"archive/zip"
	"context"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDeclaredSizeZip(t *testing.T, archivePath string, entries []struct {
	name         string
	data         []byte
	declaredSize uint64
}) {
	t.Helper()
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for _, item := range entries {
		header := &zip.FileHeader{
			Name:               item.name,
			Method:             zip.Store,
			CRC32:              crc32.ChecksumIEEE(item.data),
			CompressedSize64:   uint64(len(item.data)),
			UncompressedSize64: item.declaredSize,
		}
		entry, err := writer.CreateRaw(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(item.data); err != nil {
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

func TestUnzipRejectsDeclaredEntryAboveDefaultLimitBeforeOutput(t *testing.T) {
	base := t.TempDir()
	archivePath := filepath.Join(base, "oversized-entry.zip")
	writeDeclaredSizeZip(t, archivePath, []struct {
		name         string
		data         []byte
		declaredSize uint64
	}{
		{name: "huge.bin", declaredSize: 10<<30 + 1},
	})

	destination := filepath.Join(base, "output")
	err := UnzipDirectoryWithOptions(destination, archivePath, io.Discard, true, false)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "archive entry exceeds") {
		t.Fatalf("UnzipDirectoryWithOptions() error = %v, want archive entry size limit error", err)
	}
	if _, statErr := os.Stat(destination); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("destination was created before rejecting oversized archive: %v", statErr)
	}
}

func TestUnzipRejectsCompressedArchiveAboveConfiguredLimitBeforeOutput(t *testing.T) {
	base := t.TempDir()
	archivePath := filepath.Join(base, "archive.zip")
	writeArchiveForCommitTest(t, archivePath, map[string]string{"payload.txt": "payload"})
	destination := filepath.Join(base, "output")
	limits := DefaultArchiveExtractionLimits()
	limits.MaxArchiveBytes = 1
	err := UnzipDirectoryWithPathConflictsAndLimits(context.Background(), destination, archivePath, io.Discard, true, false, nil, nil, nil, limits)
	if err == nil || !strings.Contains(err.Error(), "archive exceeds configured compressed size limit") {
		t.Fatalf("UnzipDirectoryWithPathConflictsAndLimits() error = %v, want compressed archive size limit error", err)
	}
	if _, statErr := os.Stat(destination); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("destination was created before rejecting oversized archive: %v", statErr)
	}
}

func TestUnzipRejectsDeclaredTotalAboveDefaultLimitBeforeOutput(t *testing.T) {
	base := t.TempDir()
	archivePath := filepath.Join(base, "oversized-total.zip")
	writeDeclaredSizeZip(t, archivePath, []struct {
		name         string
		data         []byte
		declaredSize uint64
	}{
		{name: "first.bin", declaredSize: 9 << 30},
		{name: "second.bin", declaredSize: 9 << 30},
		{name: "third.bin", declaredSize: 9 << 30},
		{name: "fourth.bin", declaredSize: 9 << 30},
		{name: "fifth.bin", declaredSize: 9 << 30},
		{name: "sixth.bin", declaredSize: 9 << 30},
	})
	destination := filepath.Join(base, "output")
	err := UnzipDirectoryWithOptions(destination, archivePath, io.Discard, true, false)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "archive exceeds") {
		t.Fatalf("UnzipDirectoryWithOptions() error = %v, want total archive size limit error", err)
	}
	if _, statErr := os.Stat(destination); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("destination was created before rejecting oversized archive: %v", statErr)
	}
}
