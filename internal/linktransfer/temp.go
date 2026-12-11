package linktransfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

func removeTempFileIfSame(path string, expected os.FileInfo, expectedHash ...[]byte) error {
	if path == "" {
		return nil
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Dir(absolute))
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Base(absolute)
	current, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if expected == nil || !utils.SameFileSnapshot(expected, current) {
		return fmt.Errorf("temporary text file changed; preserved %s", path)
	}
	if len(expectedHash) > 0 && len(expectedHash[0]) > 0 {
		actualHash, hashErr := utils.HashRootFile(context.Background(), root, name, expected)
		if hashErr != nil {
			return fmt.Errorf("verify temporary text file before cleanup %s: %w", path, hashErr)
		}
		if !bytes.Equal(actualHash, expectedHash[0]) {
			return fmt.Errorf("temporary text file content changed; preserved %s", path)
		}
	}
	current, err = root.Lstat(name)
	if err != nil || !utils.SameFileSnapshot(expected, current) {
		return errors.Join(fmt.Errorf("temporary text file changed during cleanup; preserved %s", path), err)
	}
	return root.Remove(name)
}

func writeTempTextFile(text string) (string, os.FileInfo, []byte, error) {
	f, err := os.CreateTemp("", "linktransfer-text-")
	if err != nil {
		return "", nil, nil, err
	}
	name := f.Name()
	_, writeErr := f.WriteString(text)
	info, statErr := f.Stat()
	closeErr := f.Close()
	if err := errors.Join(writeErr, statErr, closeErr); err != nil {
		if info != nil {
			err = errors.Join(err, removeTempFileIfSame(name, info))
		}
		return "", nil, nil, err
	}
	hash := sha256.Sum256([]byte(text))
	return filepath.Clean(name), info, hash[:], nil
}
