package linktransfer

import (
	"testing"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

func TestParseByteSize(t *testing.T) {
	tests := []struct {
		value string
		want  int64
		ok    bool
	}{
		{value: "10GiB", want: 10 << 30, ok: true},
		{value: "500MB", want: 500 * 1000 * 1000, ok: true},
		{value: "2T", want: 2 << 40, ok: true},
		{value: "4096", want: 4096, ok: true},
		{value: "0", ok: false},
		{value: "1.5GiB", ok: false},
		{value: "9223372036854775807TiB", ok: false},
		{value: "", ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.value, func(t *testing.T) {
			got, err := parseByteSize(tc.value)
			if tc.ok {
				if err != nil || got != tc.want {
					t.Fatalf("parseByteSize(%q) = %d, %v; want %d, nil", tc.value, got, err, tc.want)
				}
			} else if err == nil {
				t.Fatalf("parseByteSize(%q) = %d, want error", tc.value, got)
			}
		})
	}
}

func TestReceiveOptionsDefaultArchiveLimits(t *testing.T) {
	options := buildRecvOptions("abc123", defaultThreads, false, false, false, false)
	if options.MaxArchiveFileBytes != utils.DefaultMaxArchiveFileBytes {
		t.Fatalf("MaxArchiveFileBytes = %d, want %d", options.MaxArchiveFileBytes, utils.DefaultMaxArchiveFileBytes)
	}
	if options.MaxArchiveTotalBytes != utils.DefaultMaxArchiveTotalBytes {
		t.Fatalf("MaxArchiveTotalBytes = %d, want %d", options.MaxArchiveTotalBytes, utils.DefaultMaxArchiveTotalBytes)
	}
	if options.MaxArchiveBytes != utils.DefaultMaxArchiveBytes {
		t.Fatalf("MaxArchiveBytes = %d, want %d", options.MaxArchiveBytes, utils.DefaultMaxArchiveBytes)
	}

	cmd := newRecvCmd(t.Context())
	fileLimit, err := cmd.Flags().GetString("max-archive-file-size")
	if err != nil {
		t.Fatal(err)
	}
	totalLimit, err := cmd.Flags().GetString("max-archive-size")
	if err != nil {
		t.Fatal(err)
	}
	compressedLimit, err := cmd.Flags().GetString("max-archive-bytes")
	if err != nil {
		t.Fatal(err)
	}
	if fileLimit != "10GiB" || totalLimit != "50GiB" || compressedLimit != "50GiB" {
		t.Fatalf("CLI archive defaults = %q/%q/%q, want 10GiB/50GiB/50GiB", fileLimit, totalLimit, compressedLimit)
	}
}
