package utils

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ValidateDestinationPaths checks the complete manifest against existing paths
// before creating directories or modifying files. Directory links are not
// followed: they can alias another destination even inside the output root.
func ValidateDestinationPaths(ctx context.Context, root *os.Root, files, folders []string, inPlace bool) error {
	checked := make(map[string]struct{})
	var checkDirectory func(string) error
	checkDirectory = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		dir = filepath.Clean(dir)
		if dir == "." {
			return nil
		}
		if !filepath.IsLocal(dir) {
			return &os.PathError{Op: "inspect directory", Path: dir, Err: fmt.Errorf("invalid output directory")}
		}
		if _, ok := checked[dir]; ok {
			return nil
		}
		if err := checkDirectory(filepath.Dir(dir)); err != nil {
			return err
		}
		info, err := root.Lstat(dir)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return &os.PathError{Op: "inspect directory", Path: dir, Err: fmt.Errorf("output directory is a symbolic link")}
			}
			if !info.IsDir() {
				return &os.PathError{Op: "inspect directory", Path: dir, Err: fmt.Errorf("existing output path is not a directory")}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return &os.PathError{Op: "inspect directory", Path: dir, Err: err}
		}
		checked[dir] = struct{}{}
		return nil
	}
	for _, folder := range folders {
		if err := checkDirectory(folder); err != nil {
			return err
		}
	}
	for _, name := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !filepath.IsLocal(name) || filepath.Clean(name) == "." {
			return &os.PathError{Op: "inspect file", Path: name, Err: fmt.Errorf("invalid output file")}
		}
		if err := checkDirectory(filepath.Dir(name)); err != nil {
			return err
		}
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return &os.PathError{Op: "inspect file", Path: name, Err: err}
		}
		if err := ValidateExistingFileType(info); err != nil {
			return &os.PathError{Op: "inspect file", Path: name, Err: err}
		}
		if inPlace && info.Mode().IsRegular() {
			shared, err := hasMultipleHardLinks(root, name, info)
			if err != nil {
				return &os.PathError{Op: "inspect file", Path: name, Err: fmt.Errorf("inspect hard links: %w", err)}
			}
			if shared {
				return &os.PathError{Op: "inspect file", Path: name, Err: fmt.Errorf("output file has multiple hard links")}
			}
		}
	}
	return nil
}
