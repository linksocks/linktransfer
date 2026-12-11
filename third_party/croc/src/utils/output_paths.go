package utils

import (
	"fmt"
	"os"
	"path/filepath"
)

// ValidateOutputPaths detects duplicate files and file/directory conflicts before writing.
func ValidateOutputPaths(files, folders []string) error {
	seen := make(map[string]struct{}, len(files))
	for _, filename := range files {
		name := filepath.Clean(filename)
		if _, exists := seen[name]; exists {
			return fmt.Errorf("conflicting output path: %q", name)
		}
		seen[name] = struct{}{}
	}
	checkDirectory := func(dir string) error {
		for {
			if _, exists := seen[dir]; exists {
				return fmt.Errorf("conflicting output path: %q is both a file and a directory", dir)
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				return nil
			}
			dir = parent
		}
	}
	for name := range seen {
		if err := checkDirectory(filepath.Dir(name)); err != nil {
			return err
		}
	}
	for _, folder := range folders {
		if err := checkDirectory(filepath.Clean(folder)); err != nil {
			return err
		}
	}
	return nil
}

// ValidateExistingFileType allows regular files and replaceable symbolic links.
func ValidateExistingFileType(info os.FileInfo) error {
	if info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	return fmt.Errorf("unsupported existing output type: %s", info.Mode())
}
