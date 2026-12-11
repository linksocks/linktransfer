package croc

import (
	"fmt"
	"sort"
)

func (c *Client) validateFileRequest(request RemoteFileRequest) error {
	index := request.FilesToTransferCurrentNum
	if !c.Options.IsSender || !c.Step2FileInfoTransferred || c.Step3RecipientRequestFile || index < 0 || index >= len(c.FilesToTransfer) {
		return fmt.Errorf("invalid file request: unexpected file index or transfer state")
	}
	size := c.FilesToTransfer[index].Size
	ranges := request.CurrentFileChunkRanges
	if len(ranges) > maxRemoteFileRequestRanges {
		return fmt.Errorf("invalid file request: too many chunk ranges")
	}
	if size <= 0 {
		return fmt.Errorf("invalid file request: file has no data")
	}
	if len(ranges) == 0 {
		return nil
	}
	if len(ranges) < 3 || len(ranges)%2 != 1 || ranges[0] != transferChunkSize {
		return fmt.Errorf("invalid file request: malformed chunk ranges")
	}
	var previousEnd int64
	for j := 1; j < len(ranges); j += 2 {
		start, count := ranges[j], ranges[j+1]
		if start < 0 || start%transferChunkSize != 0 || start >= size || count <= 0 || count > blocksFor(size-start, transferChunkSize) {
			return fmt.Errorf("invalid file request: chunk range is outside the file")
		}
		first := start / transferChunkSize
		if first < previousEnd {
			return fmt.Errorf("invalid file request: overlapping or unordered chunk ranges")
		}
		previousEnd = first + count
	}
	return nil
}

func chunkRequested(ranges []int64, offset int64) bool {
	if len(ranges) == 0 {
		return true
	}
	n := sort.Search((len(ranges)-1)/2, func(i int) bool { return ranges[1+2*i] > offset }) - 1
	if n < 0 {
		return false
	}
	start, count := ranges[1+2*n], ranges[2+2*n]
	return offset >= start && (offset-start)/transferChunkSize < count
}

func requestedBytes(size int64, ranges []int64) int64 {
	if len(ranges) == 0 {
		return size
	}
	var total int64
	for j := 1; j < len(ranges); j += 2 {
		start, count := ranges[j], ranges[j+1]
		remaining := size - start
		if count >= blocksFor(remaining, transferChunkSize) {
			total += remaining
		} else {
			total += count * transferChunkSize
		}
	}
	return total
}
