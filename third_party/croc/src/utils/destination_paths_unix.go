//go:build unix

package utils

import (
	"fmt"
	"os"
	"syscall"
)

func hasMultipleHardLinks(_ *os.Root, _ string, info os.FileInfo) (bool, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, fmt.Errorf("file link count is unavailable")
	}
	return stat.Nlink > 1, nil
}
