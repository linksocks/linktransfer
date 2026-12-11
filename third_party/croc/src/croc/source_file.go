package croc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

type temporarySourceFile struct {
	path      string
	info      os.FileInfo
	hash      []byte
	algorithm string
}

func removeOwnedTempFile(path string, expected os.FileInfo, expectedHash []byte, algorithm string) error {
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
		return fmt.Errorf("temporary source file changed; preserved %s", path)
	}
	if len(expectedHash) > 0 {
		if algorithm == "" {
			return fmt.Errorf("temporary source file hash algorithm is unavailable; preserved %s", path)
		}
		actualHash, hashErr := utils.HashRootFileCtx(context.Background(), root, name, algorithm)
		if hashErr != nil {
			return fmt.Errorf("verify temporary source file before cleanup %s: %w", path, hashErr)
		}
		if !bytes.Equal(actualHash, expectedHash) {
			return fmt.Errorf("temporary source file content changed; preserved %s", path)
		}
	}
	current, err = root.Lstat(name)
	if err != nil || !utils.SameFileSnapshot(expected, current) {
		return errors.Join(fmt.Errorf("temporary source file changed during cleanup; preserved %s", path), err)
	}
	return root.Remove(name)
}

// RemoveTemporaryFile removes a generated archive only while its original identity and content remain unchanged.
func RemoveTemporaryFile(file FileInfo) error {
	if !file.TempFile {
		return nil
	}
	if file.sourceInfo == nil {
		return fmt.Errorf("generated archive identity is unavailable: %s", filepath.Join(file.FolderSource, file.Name))
	}
	if len(file.tempContentHash) == 0 || file.tempHashAlgorithm == "" {
		return fmt.Errorf("generated archive content identity is unavailable; preserved %s", filepath.Join(file.FolderSource, file.Name))
	}
	root, err := openSourceRoot(file)
	if err != nil {
		return err
	}
	defer root.Close()
	actual, err := root.Lstat(file.Name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !actual.Mode().IsRegular() || !utils.SameFileSnapshot(file.sourceInfo, actual) {
		return fmt.Errorf("generated archive changed; preserved %s", filepath.Join(file.FolderSource, file.Name))
	}
	currentHash, hashErr := utils.HashRootFileCtx(context.Background(), root, file.Name, file.tempHashAlgorithm)
	if hashErr != nil {
		return fmt.Errorf("verify generated archive before cleanup %s: %w", filepath.Join(file.FolderSource, file.Name), hashErr)
	}
	if !bytes.Equal(currentHash, file.tempContentHash) {
		return fmt.Errorf("generated archive content changed; preserved %s", filepath.Join(file.FolderSource, file.Name))
	}
	current, statErr := root.Lstat(file.Name)
	if statErr != nil || !utils.SameFileSnapshot(file.sourceInfo, current) {
		return errors.Join(fmt.Errorf("generated archive changed during cleanup; preserved %s", filepath.Join(file.FolderSource, file.Name)), statErr)
	}
	return root.Remove(file.Name)
}
func validateSourceMetadata(filename string, actual os.FileInfo, expected FileInfo) error {
	if actual.Mode().Type() != expected.Mode.Type() || actual.Size() != expected.Size ||
		(!expected.ModTime.IsZero() && !actual.ModTime().Equal(expected.ModTime)) {
		return &FileOperationError{Operation: "inspect source file", Path: filename, Err: fmt.Errorf("source file changed since selection")}
	}
	return nil
}

func sourcePathSnapshot(filename string, expected os.FileInfo) (os.FileInfo, os.FileInfo, error) {
	absolute, err := filepath.Abs(filename)
	if err != nil {
		return nil, nil, err
	}
	parentRoot, err := os.OpenRoot(filepath.Dir(absolute))
	if err != nil {
		return nil, nil, err
	}
	defer parentRoot.Close()
	parentInfo, err := parentRoot.Stat(".")
	if err != nil {
		return nil, nil, err
	}
	info, err := parentRoot.Lstat(filepath.Base(absolute))
	if err != nil {
		return nil, nil, err
	}
	if expected != nil && !utils.SameFileSnapshot(expected, info) {
		return nil, nil, fmt.Errorf("source file changed while selecting: %s", absolute)
	}
	return parentInfo, info, nil
}

func openSourceRoot(expected FileInfo) (*os.Root, error) {
	parentInfo, err := os.Stat(expected.FolderSource)
	if err != nil {
		return nil, &FileOperationError{Operation: "inspect source directory", Path: expected.FolderSource, Err: err}
	}
	if expected.sourceParentInfo != nil && !os.SameFile(expected.sourceParentInfo, parentInfo) {
		return nil, &FileOperationError{Operation: "inspect source directory", Path: expected.FolderSource, Err: fmt.Errorf("source directory changed since selection")}
	}
	root, err := os.OpenRoot(expected.FolderSource)
	if err != nil {
		return nil, &FileOperationError{Operation: "open source directory", Path: expected.FolderSource, Err: err}
	}
	opened, err := root.Stat(".")
	if err != nil || (expected.sourceParentInfo != nil && !os.SameFile(expected.sourceParentInfo, opened)) {
		return nil, errors.Join(&FileOperationError{Operation: "inspect source directory", Path: expected.FolderSource, Err: fmt.Errorf("source directory changed while opening")}, err, root.Close())
	}
	return root, nil
}

func validateSourcePath(filename string, expected FileInfo) error {
	root, err := openSourceRoot(expected)
	if err != nil {
		return err
	}
	defer root.Close()
	actual, err := root.Lstat(expected.Name)
	if err != nil {
		return &FileOperationError{Operation: "inspect source file", Path: filename, Err: err}
	}
	if expected.sourceInfo != nil && !utils.SameFileSnapshot(expected.sourceInfo, actual) {
		return &FileOperationError{Operation: "inspect source file", Path: filename, Err: fmt.Errorf("source file changed since selection")}
	}
	return validateSourceMetadata(filename, actual, expected)
}
func validateOpenSource(file *os.File, expected FileInfo) error {
	actual, err := file.Stat()
	if err != nil {
		return &FileOperationError{Operation: "inspect source file", Path: file.Name(), Err: err}
	}
	if expected.sourceInfo != nil && !utils.SameFileSnapshot(expected.sourceInfo, actual) {
		return &FileOperationError{Operation: "inspect source file", Path: file.Name(), Err: fmt.Errorf("source file changed since selection")}
	}
	return validateSourceMetadata(file.Name(), actual, expected)
}
func (c *Client) validateSourceFiles() error {
	for _, info := range c.FilesToTransfer {
		if err := c.ctxErr(); err != nil {
			return err
		}
		filename := filepath.Join(info.FolderSource, info.Name)
		root, err := openSourceRoot(info)
		if err != nil {
			return err
		}
		actual, err := root.Lstat(info.Name)
		if err != nil {
			root.Close()
			return &FileOperationError{Operation: "inspect source file", Path: filename, Err: err}
		}
		if info.sourceInfo != nil && !utils.SameFileSnapshot(info.sourceInfo, actual) {
			root.Close()
			return &FileOperationError{Operation: "inspect source file", Path: filename, Err: fmt.Errorf("source file changed since selection")}
		}
		if err := validateSourceMetadata(filename, actual, info); err != nil {
			root.Close()
			return err
		}
		if info.Mode&os.ModeSymlink != 0 {
			target, err := root.Readlink(info.Name)
			if err != nil || target != info.Symlink {
				root.Close()
				return &FileOperationError{Operation: "inspect source file", Path: filename, Err: errors.Join(fmt.Errorf("source symlink target changed since selection"), err)}
			}
		}
		hash, hashErr := c.stop.hashRootFile(root, info.Name, c.Options.HashAlgorithm)
		if hashErr != nil {
			root.Close()
			return &FileOperationError{Operation: "verify source file", Path: filename, Err: hashErr}
		}
		if !bytes.Equal(hash, info.Hash) {
			root.Close()
			return &FileOperationError{Operation: "verify source file", Path: filename, Err: fmt.Errorf("source content changed since selection")}
		}
		current, currentErr := root.Lstat(info.Name)
		closeErr := root.Close()
		if currentErr != nil || !utils.SameFileSnapshot(actual, current) || closeErr != nil {
			return &FileOperationError{Operation: "inspect source file", Path: filename, Err: errors.Join(fmt.Errorf("source file changed during verification"), currentErr, closeErr)}
		}
	}
	return nil
}
