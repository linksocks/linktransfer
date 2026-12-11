package utils

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	DefaultMaxArchiveFileBytes  int64  = 10 << 30
	DefaultMaxArchiveTotalBytes int64  = 50 << 30
	DefaultMaxArchiveBytes      int64  = 50 << 30
	DefaultMaxArchiveEntries           = 100000
	MaxArchiveDirectoryBytes           = 128 << 20
	zipDirectoryEndSignature    uint32 = 0x06054b50
	zip64DirectoryEndSignature  uint32 = 0x06064b50
	zip64LocatorSignature       uint32 = 0x07064b50
)

var (
	errArchiveEntrySizeLimit      = errors.New("archive entry exceeds configured size limit")
	errArchiveTotalSizeLimit      = errors.New("archive exceeds configured expanded size limit")
	errArchiveCompressedSizeLimit = errors.New("archive exceeds configured compressed size limit")
	errArchiveEntryCountLimit     = errors.New("archive exceeds configured entry count limit")
	errArchiveDirectorySizeLimit  = errors.New("archive central directory exceeds configured size limit")
)

type ArchiveExtractionLimits struct {
	MaxFileBytes    int64
	MaxTotalBytes   int64
	MaxArchiveBytes int64
	MaxEntries      int
}

func DefaultArchiveExtractionLimits() ArchiveExtractionLimits {
	return ArchiveExtractionLimits{
		MaxFileBytes:    DefaultMaxArchiveFileBytes,
		MaxTotalBytes:   DefaultMaxArchiveTotalBytes,
		MaxArchiveBytes: DefaultMaxArchiveBytes,
		MaxEntries:      DefaultMaxArchiveEntries,
	}
}

func normalizeArchiveExtractionLimits(limits ArchiveExtractionLimits) (ArchiveExtractionLimits, error) {
	if limits.MaxArchiveBytes == 0 {
		limits.MaxArchiveBytes = DefaultMaxArchiveBytes
	}
	if limits.MaxArchiveBytes < 0 {
		return limits, fmt.Errorf("maximum compressed archive size cannot be negative")
	}
	if limits.MaxFileBytes <= 0 {
		return limits, fmt.Errorf("maximum archive file size must be positive")
	}
	if limits.MaxTotalBytes <= 0 {
		return limits, fmt.Errorf("maximum archive expanded size must be positive")
	}
	if limits.MaxEntries == 0 {
		limits.MaxEntries = DefaultMaxArchiveEntries
	}
	if limits.MaxEntries < 0 {
		return limits, fmt.Errorf("maximum archive entry count must be positive")
	}
	return limits, nil
}

func validateArchiveExtractionLimits(limits ArchiveExtractionLimits) error {
	_, err := normalizeArchiveExtractionLimits(limits)
	return err
}

func validateArchiveDirectory(source string, limits ArchiveExtractionLimits) error {
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	return validateArchiveFile(file, limits)
}

func validateArchiveFile(file *os.File, limits ArchiveExtractionLimits) error {
	limits, err := normalizeArchiveExtractionLimits(limits)
	if err != nil {
		return err
	}
	if file == nil {
		return fmt.Errorf("archive file is nil")
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("archive source is not a regular file")
	}
	if info.Size() > limits.MaxArchiveBytes {
		return fmt.Errorf("%w: archive has %d bytes, limit is %d bytes", errArchiveCompressedSizeLimit, info.Size(), limits.MaxArchiveBytes)
	}
	if info.Size() < 22 {
		return nil
	}
	tailSize := int64(22 + 65535)
	if info.Size() < tailSize {
		tailSize = info.Size()
	}
	tail := make([]byte, int(tailSize))
	if _, err := file.ReadAt(tail, info.Size()-tailSize); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	end := -1
	for i := len(tail) - 22; i >= 0; i-- {
		if binary.LittleEndian.Uint32(tail[i:i+4]) != zipDirectoryEndSignature {
			continue
		}
		commentLength := int(binary.LittleEndian.Uint16(tail[i+20 : i+22]))
		if i+22+commentLength <= len(tail) {
			end = i
			break
		}
	}
	if end < 0 {
		return nil
	}
	entryCount := uint64(binary.LittleEndian.Uint16(tail[end+10 : end+12]))
	directorySize := uint64(binary.LittleEndian.Uint32(tail[end+12 : end+16]))
	if end >= 20 && binary.LittleEndian.Uint32(tail[end-20:end-16]) == zip64LocatorSignature {
		zip64Offset := int64(binary.LittleEndian.Uint64(tail[end-12 : end-4]))
		var zip64End [56]byte
		if _, readErr := file.ReadAt(zip64End[:], zip64Offset); readErr == nil && binary.LittleEndian.Uint32(zip64End[:4]) == zip64DirectoryEndSignature {
			entryCount = binary.LittleEndian.Uint64(zip64End[32:40])
			directorySize = binary.LittleEndian.Uint64(zip64End[40:48])
		}
	}
	if entryCount > uint64(limits.MaxEntries) {
		return fmt.Errorf("%w: archive declares %d entries, limit is %d", errArchiveEntryCountLimit, entryCount, limits.MaxEntries)
	}
	if directorySize > MaxArchiveDirectoryBytes {
		return fmt.Errorf("%w: archive declares %d bytes, limit is %d", errArchiveDirectorySizeLimit, directorySize, MaxArchiveDirectoryBytes)
	}
	return nil
}
func validateArchiveEntrySizes(files []*zip.File, limits ArchiveExtractionLimits) error {
	limits, err := normalizeArchiveExtractionLimits(limits)
	if err != nil {
		return err
	}
	if len(files) > limits.MaxEntries {
		return fmt.Errorf("%w: archive has %d entries, limit is %d", errArchiveEntryCountLimit, len(files), limits.MaxEntries)
	}
	var total uint64
	maxFile := uint64(limits.MaxFileBytes)
	maxTotal := uint64(limits.MaxTotalBytes)
	for _, file := range files {
		if file.FileInfo().IsDir() {
			continue
		}
		size := file.UncompressedSize64
		if size > maxFile {
			return fmt.Errorf("%w: %s declares %d bytes, limit is %d bytes", errArchiveEntrySizeLimit, file.Name, size, limits.MaxFileBytes)
		}
		if total > maxTotal || size > maxTotal-total {
			return fmt.Errorf("%w: declared size exceeds %d bytes", errArchiveTotalSizeLimit, limits.MaxTotalBytes)
		}
		total += size
	}
	return nil
}

type archiveBudgetWriter struct {
	writer     io.Writer
	path       string
	limits     ArchiveExtractionLimits
	totalBytes *int64
	fileBytes  int64
}

func (w *archiveBudgetWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	size := int64(len(p))
	if size > w.limits.MaxFileBytes-w.fileBytes {
		return 0, fmt.Errorf("%w: %s", errArchiveEntrySizeLimit, w.path)
	}
	if w.totalBytes == nil || size > w.limits.MaxTotalBytes-*w.totalBytes {
		return 0, fmt.Errorf("%w", errArchiveTotalSizeLimit)
	}
	n, err := w.writer.Write(p)
	w.fileBytes += int64(n)
	*w.totalBytes += int64(n)
	return n, err
}

type archiveTempFile struct {
	path string
	info os.FileInfo
	hash []byte
}

type stagedArchiveFile struct {
	temp         *archiveTempFile
	entryPath    string
	existing     os.FileInfo
	existingHash []byte
	hash         []byte
	mode         os.FileMode
}
