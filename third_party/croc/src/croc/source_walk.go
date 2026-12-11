package croc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

type sourceWalkCallback func(pathName string, info, parentInfo os.FileInfo, emptyDirectory bool) error

func readSourceDirectory(root *os.Root) ([]os.DirEntry, os.FileInfo, error) {
	before, err := root.Stat(".")
	if err != nil {
		return nil, nil, err
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, nil, err
	}
	entries, readErr := dir.ReadDir(-1)
	after, statErr := root.Stat(".")
	closeErr := dir.Close()
	if err := errors.Join(readErr, statErr, closeErr); err != nil {
		return nil, nil, err
	}
	if !utils.SameFileSnapshot(before, after) {
		return nil, nil, fmt.Errorf("source directory changed while reading")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, before, nil
}

func walkSourcePath(ctx context.Context, pathName string, expected os.FileInfo, callback sourceWalkCallback) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if callback == nil {
		return fmt.Errorf("source walk callback is nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	absolute, err := filepath.Abs(pathName)
	if err != nil {
		return err
	}
	parentPath := filepath.Dir(absolute)
	parentRoot, err := os.OpenRoot(parentPath)
	if err != nil {
		return fmt.Errorf("open source parent %s: %w", parentPath, err)
	}
	defer parentRoot.Close()
	parentInfo, err := parentRoot.Stat(".")
	if err != nil {
		return err
	}
	name := filepath.Base(absolute)
	info, err := parentRoot.Lstat(name)
	if err != nil {
		return err
	}
	if expected != nil && !utils.SameFileSnapshot(expected, info) {
		return fmt.Errorf("source path changed before traversal: %s", absolute)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		if err := callback(absolute, info, parentInfo, false); err != nil && !errors.Is(err, filepath.SkipDir) {
			return err
		}
		current, err := parentRoot.Lstat(name)
		if err != nil || !utils.SameFileSnapshot(info, current) {
			return errors.Join(fmt.Errorf("source path changed during traversal: %s", absolute), err)
		}
		return nil
	}

	root, err := parentRoot.OpenRoot(name)
	if err != nil {
		return fmt.Errorf("open source directory %s: %w", absolute, err)
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !utils.SameFileSnapshot(info, opened) {
		return errors.Join(fmt.Errorf("source directory changed while opening: %s", absolute), err)
	}
	entries, directoryInfo, err := readSourceDirectory(root)
	if err != nil {
		return fmt.Errorf("read source directory %s: %w", absolute, err)
	}
	if err := callback(absolute, directoryInfo, parentInfo, len(entries) == 0); err != nil {
		if errors.Is(err, filepath.SkipDir) {
			return nil
		}
		return err
	}
	current, err := parentRoot.Lstat(name)
	if err != nil || !utils.SameFileSnapshot(directoryInfo, current) {
		return errors.Join(fmt.Errorf("source directory changed during traversal: %s", absolute), err)
	}
	if err := walkSourceDirectory(ctx, root, absolute, directoryInfo, entries, callback); err != nil {
		return err
	}
	finalRootInfo, statErr := root.Stat(".")
	finalPathInfo, pathErr := parentRoot.Lstat(name)
	if statErr != nil || pathErr != nil || !utils.SameFileSnapshot(directoryInfo, finalRootInfo) || !utils.SameFileSnapshot(directoryInfo, finalPathInfo) {
		return errors.Join(fmt.Errorf("source directory changed during traversal: %s", absolute), statErr, pathErr)
	}
	return nil
}

func walkSourceDirectory(ctx context.Context, root *os.Root, dirPath string, dirInfo os.FileInfo, entries []os.DirEntry, callback sourceWalkCallback) error {
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		pathName := filepath.Join(dirPath, name)
		info, err := root.Lstat(name)
		if err != nil {
			return fmt.Errorf("inspect source entry %s: %w", pathName, err)
		}
		if info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
			childRoot, err := root.OpenRoot(name)
			if err != nil {
				return fmt.Errorf("open source directory %s: %w", pathName, err)
			}
			childInfo, statErr := childRoot.Stat(".")
			if statErr != nil || !utils.SameFileSnapshot(info, childInfo) {
				return errors.Join(fmt.Errorf("source directory changed while opening: %s", pathName), statErr, childRoot.Close())
			}
			childEntries, readInfo, readErr := readSourceDirectory(childRoot)
			if readErr != nil || !utils.SameFileSnapshot(childInfo, readInfo) {
				return errors.Join(fmt.Errorf("source directory changed while reading: %s", pathName), readErr, childRoot.Close())
			}
			callbackErr := callback(pathName, readInfo, dirInfo, len(childEntries) == 0)
			if callbackErr != nil {
				current, pathErr := root.Lstat(name)
				closeErr := childRoot.Close()
				if pathErr != nil || !utils.SameFileSnapshot(readInfo, current) {
					return errors.Join(fmt.Errorf("source directory changed during traversal: %s", pathName), callbackErr, pathErr, closeErr)
				}
				if errors.Is(callbackErr, filepath.SkipDir) {
					if closeErr != nil {
						return closeErr
					}
					continue
				}
				return errors.Join(callbackErr, closeErr)
			}
			current, pathErr := root.Lstat(name)
			if pathErr != nil || !utils.SameFileSnapshot(readInfo, current) {
				return errors.Join(fmt.Errorf("source directory changed during traversal: %s", pathName), pathErr, childRoot.Close())
			}
			walkErr := walkSourceDirectory(ctx, childRoot, pathName, readInfo, childEntries, callback)
			finalChildInfo, statErr := childRoot.Stat(".")
			finalPathInfo, finalPathErr := root.Lstat(name)
			closeErr := childRoot.Close()
			if walkErr != nil || statErr != nil || finalPathErr != nil || !utils.SameFileSnapshot(readInfo, finalChildInfo) || !utils.SameFileSnapshot(readInfo, finalPathInfo) {
				return errors.Join(fmt.Errorf("source directory changed during traversal: %s", pathName), walkErr, statErr, finalPathErr, closeErr)
			}
			if closeErr != nil {
				return closeErr
			}
			continue
		}

		callbackErr := callback(pathName, info, dirInfo, false)
		if callbackErr != nil && !errors.Is(callbackErr, filepath.SkipDir) {
			return callbackErr
		}
		current, err := root.Lstat(name)
		if err != nil || !utils.SameFileSnapshot(info, current) {
			return errors.Join(fmt.Errorf("source entry changed during traversal: %s", pathName), err)
		}
	}
	finalInfo, err := root.Stat(".")
	if err != nil || !utils.SameFileSnapshot(dirInfo, finalInfo) {
		return errors.Join(fmt.Errorf("source directory changed during traversal: %s", dirPath), err)
	}
	return nil
}
