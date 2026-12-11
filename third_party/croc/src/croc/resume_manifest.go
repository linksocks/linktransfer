package croc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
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

func buildResumeManifest(ctx context.Context, filename string, size int64, budget int) (int64, []byte, error) {
	file, err := os.Open(filename)
	if err != nil {
		return 0, nil, err
	}
	defer file.Close()
	return buildResumeManifestFile(ctx, file, size, budget)
}

func buildResumeManifestRoot(ctx context.Context, root *os.Root, name string, size int64, budget int) (blockSize int64, digests []byte, retErr error) {
	before, err := root.Lstat(name)
	if err != nil {
		return 0, nil, err
	}
	file, err := root.Open(name)
	if err != nil {
		return 0, nil, err
	}
	defer func() {
		retErr = errors.Join(retErr, file.Close())
	}()
	opened, err := file.Stat()
	if err != nil || !utils.SameFileSnapshot(before, opened) {
		return 0, nil, errors.Join(fmt.Errorf("source file changed while opening: %s", name), err)
	}
	blockSize, digests, retErr = buildResumeManifestFile(ctx, file, size, budget)
	if retErr != nil {
		return 0, nil, retErr
	}
	after, statErr := file.Stat()
	current, pathErr := root.Lstat(name)
	if statErr != nil || pathErr != nil || !utils.SameFileSnapshot(opened, after) || !utils.SameFileSnapshot(opened, current) {
		return 0, nil, errors.Join(fmt.Errorf("source file changed while building resume manifest: %s", name), statErr, pathErr)
	}
	return blockSize, digests, nil
}

func buildResumeManifestFile(ctx context.Context, file *os.File, size int64, budget int) (int64, []byte, error) {
	chunks := blocksFor(size, transferChunkSize)
	maxBlocks := min(maxResumeBlocks, budget/sha256.Size)
	if chunks < 2 || maxBlocks < 2 {
		return 0, nil, nil
	}
	blockSize := blocksFor(chunks, int64(maxBlocks)) * transferChunkSize
	blocks := blocksFor(size, blockSize)
	info, err := file.Stat()
	if err != nil {
		return 0, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() != size {
		return 0, nil, fmt.Errorf("source file changed: %s", file.Name())
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, nil, err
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
	relative, err := c.receiveRelativePath(filename)
	if err != nil {
		return &FileOperationError{Operation: "verify file", Path: filename, Err: err}
	}
	root, err := c.receiveRoot()
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()
	hash, err := c.stop.hashRootFile(root, relative, c.Options.HashAlgorithm)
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
