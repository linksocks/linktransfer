package utils

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
)

// SameFileSnapshot compares identity as well as attributes that describe a file's current contents.
func SameFileSnapshot(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}

func HashRootFile(ctx context.Context, root *os.Root, name string, expected os.FileInfo) ([]byte, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %q", name)
	}
	if expected != nil && !SameFileSnapshot(expected, before) {
		return nil, fmt.Errorf("destination changed during transfer: %q", name)
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	opened, statErr := file.Stat()
	if statErr != nil || !SameFileSnapshot(before, opened) {
		return nil, errors.Join(fmt.Errorf("destination changed while hashing: %q", name), statErr, file.Close())
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, contextReader{ctx: ctx, Reader: file})
	if copyErr == nil {
		_, copyErr = file.Seek(0, io.SeekStart)
	}
	confirmHash := sha256.New()
	if copyErr == nil {
		_, copyErr = io.Copy(confirmHash, contextReader{ctx: ctx, Reader: file})
	}
	after, afterErr := file.Stat()
	closeErr := file.Close()
	current, currentErr := root.Lstat(name)
	if err := errors.Join(copyErr, closeErr, afterErr, currentErr); err != nil {
		return nil, err
	}
	if !bytes.Equal(hash.Sum(nil), confirmHash.Sum(nil)) || !SameFileSnapshot(before, after) || !SameFileSnapshot(before, current) {
		return nil, fmt.Errorf("destination changed while hashing: %q", name)
	}
	return confirmHash.Sum(nil), nil
}

func VerifyRootFileHash(ctx context.Context, root *os.Root, name string, expected []byte) error {
	actual, err := HashRootFile(ctx, root, name, nil)
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, expected) {
		return fmt.Errorf("file content changed: %q", name)
	}
	return nil
}

func VerifyFileHashes(ctx context.Context, rootPath string, hashes map[string][]byte) error {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	for name, expected := range hashes {
		if err := VerifyRootFileHash(ctx, root, name, expected); err != nil {
			return err
		}
	}
	return nil
}

func CheckDestinationSnapshot(root *os.Root, name string, expected os.FileInfo) error {
	actual, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		actual, err = nil, nil
	}
	if err != nil {
		return err
	}
	if !SameFileSnapshot(expected, actual) {
		return fmt.Errorf("destination changed during transfer: %q", name)
	}
	return nil
}

func chmodRootFile(root *os.Root, name string, expected os.FileInfo, mode os.FileMode) error {
	if err := CheckDestinationSnapshot(root, name, expected); err != nil {
		return err
	}
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	opened, err := file.Stat()
	if err != nil || !SameFileSnapshot(expected, opened) {
		return errors.Join(fmt.Errorf("destination changed while opening for permission update: %q", name), err, file.Close())
	}
	if err := file.Chmod(mode); err != nil {
		return errors.Join(err, file.Close())
	}
	updated, statErr := file.Stat()
	closeErr := file.Close()
	if err := errors.Join(statErr, closeErr); err != nil {
		return err
	}
	current, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !SameFileSnapshot(updated, current) {
		return fmt.Errorf("destination changed while applying permissions: %q", name)
	}
	return nil
}

// InstallArchiveFile publishes a verified temporary file without overwriting a destination
// that was absent when overwrite authorization was checked.
func InstallArchiveFile(ctx context.Context, root *os.Root, temp, name string, expected os.FileInfo, expectedHash ...[]byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := CheckDestinationSnapshot(root, name, expected); err != nil {
		return err
	}
	if expected != nil && expected.Mode().IsRegular() && len(expectedHash) > 0 && len(expectedHash[0]) > 0 {
		actualHash, err := HashRootFile(ctx, root, name, expected)
		if err != nil {
			return fmt.Errorf("destination changed after overwrite approval: %w", err)
		}
		if !bytes.Equal(actualHash, expectedHash[0]) {
			return fmt.Errorf("destination content changed after overwrite approval: %q", name)
		}
	}
	if expected != nil {
		return root.Rename(temp, name)
	}
	if err := root.Link(temp, name); err == nil {
		return root.Remove(temp)
	} else if errors.Is(err, os.ErrExist) {
		return err
	}
	// Filesystems without hard links still support exclusive file creation.
	src, err := root.Open(temp)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	dst, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	created, statErr := dst.Stat()
	_, copyErr := io.Copy(dst, contextReader{ctx: ctx, Reader: src})
	if copyErr == nil {
		copyErr = ctx.Err()
	}
	if copyErr == nil {
		copyErr = dst.Chmod(info.Mode().Perm())
	}
	closeErr := dst.Close()
	if err := errors.Join(statErr, copyErr, closeErr); err != nil {
		if actual, e := root.Lstat(name); e == nil && created != nil && os.SameFile(created, actual) {
			err = errors.Join(err, root.Remove(name))
		}
		return err
	}
	if err := root.Chtimes(name, info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	return root.Remove(temp)
}
