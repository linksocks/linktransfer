package croc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"

	"github.com/linksocks/linktransfer/third_party/croc/src/models"
	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

const (
	transferChunkSize      = int64(models.TCP_BUFFER_SIZE / 2)
	maxResumeBlocks        = 4096
	maxResumeManifestBytes = 8 << 20
)

func blocksFor(size, blockSize int64) int64 {
	if size <= 0 || blockSize <= 0 {
		return 0
	}
	return 1 + (size-1)/blockSize
}

// Build a bounded manifest of SHA-256 block digests. Larger files use larger
// blocks so the metadata does not grow without bound.
func buildResumeManifest(ctx context.Context, filename string, size int64, budget int) (int64, []byte, error) {
	chunks := blocksFor(size, transferChunkSize)
	maxBlocks := min(maxResumeBlocks, budget/sha256.Size)
	if chunks < 2 || maxBlocks < 2 {
		return 0, nil, nil
	}
	blockSize := blocksFor(chunks, int64(maxBlocks)) * transferChunkSize
	blocks := blocksFor(size, blockSize)
	file, err := os.Open(filename)
	if err != nil {
		return 0, nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() != size {
		return 0, nil, fmt.Errorf("source file changed: %s", filename)
	}
	reader := utils.NewCtxFile(ctx, file)
	digests := make([]byte, 0, int(blocks)*sha256.Size)
	hash := sha256.New()
	for offset := int64(0); offset < size; {
		length := min(blockSize, size-offset)
		hash.Reset()
		if _, err := io.CopyN(hash, reader, length); err != nil {
			return 0, nil, err
		}
		digests = hash.Sum(digests)
		offset += length
	}
	return blockSize, digests, nil
}

func verifiedMissingRanges(ctx context.Context, file *os.File, info FileInfo) ([]int64, error) {
	blockSize := info.ResumeBlockSize
	if blockSize < transferChunkSize || blockSize%transferChunkSize != 0 {
		return nil, nil
	}
	blocks := blocksFor(info.Size, blockSize)
	if blocks < 1 || blocks > maxResumeBlocks || int64(len(info.ResumeHashes)) != blocks*sha256.Size {
		return nil, nil
	}
	ranges := []int64{transferChunkSize}
	hash := sha256.New()
	reader := utils.NewCtxFile(ctx, file)
	for block, offset := int64(0), int64(0); offset < info.Size; block++ {
		length := min(blockSize, info.Size-offset)
		hash.Reset()
		section := io.NewSectionReader(reader, offset, length)
		if _, err := io.CopyN(hash, section, length); err != nil {
			return nil, err
		}
		if !bytes.Equal(hash.Sum(nil), info.ResumeHashes[block*sha256.Size:(block+1)*sha256.Size]) {
			count := blocksFor(length, transferChunkSize)
			n := len(ranges)
			if n > 1 && ranges[n-2]+ranges[n-1]*transferChunkSize == offset {
				ranges[n-1] += count
			} else {
				ranges = append(ranges, offset, count)
			}
		}
		offset += length
	}
	// An empty request means all chunks in the existing wire protocol. This also
	// recovers from an inconsistent manifest rather than accepting unverified data.
	if len(ranges) == 1 {
		return nil, nil
	}
	return ranges, nil
}

func (c *Client) verifyReceivedFile(filename string, info FileInfo) error {
	hash, err := c.stop.hash(filename, c.Options.HashAlgorithm)
	if err != nil {
		if c.stop.ctx.Err() != nil {
			return c.stop.ctx.Err()
		}
		return &FileOperationError{Operation: "verify file", Path: filename, Err: err}
	}
	if !bytes.Equal(hash, info.Hash) {
		return &FileOperationError{Operation: "verify file", Path: filename, Err: fmt.Errorf("file checksum does not match sender")}
	}
	return nil
}
