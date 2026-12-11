package croc

import (
	"encoding/json"
	"fmt"
)

const (
	maxSenderManifestBytes     = 16 << 20
	maxSenderManifestEntries   = 100000
	maxRemoteFileRequestBytes  = 256 << 10
	maxRemoteFileRequestRanges = 2*maxResumeBlocks + 1
)

func decodeRemoteFileRequest(data []byte) (RemoteFileRequest, error) {
	if len(data) > maxRemoteFileRequestBytes {
		return RemoteFileRequest{}, fmt.Errorf("recipient request exceeds %d bytes", maxRemoteFileRequestBytes)
	}
	var request RemoteFileRequest
	if err := json.Unmarshal(data, &request); err != nil {
		return RemoteFileRequest{}, err
	}
	if len(request.CurrentFileChunkRanges) > maxRemoteFileRequestRanges {
		return RemoteFileRequest{}, fmt.Errorf("recipient request contains too many chunk ranges")
	}
	return request, nil
}
