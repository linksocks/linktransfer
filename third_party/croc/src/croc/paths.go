package croc

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

func ensureEmptyFolder(root *os.Root, folderPath string) error {
	if info, err := root.Lstat(folderPath); err == nil && !info.IsDir() {
		return &FileOperationError{Operation: "create directory", Path: folderPath, Err: fmt.Errorf("existing path is not a directory")}
	} else if err != nil && !os.IsNotExist(err) {
		return &FileOperationError{Operation: "inspect directory", Path: folderPath, Err: err}
	}
	if err := root.MkdirAll(folderPath, os.ModePerm); err != nil {
		return &FileOperationError{Operation: "create directory", Path: folderPath, Err: err}
	}
	return nil
}

func removeOutputPath(path string) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()
	if err := root.Remove(path); err != nil {
		return &FileOperationError{Operation: "remove file", Path: path, Err: err}
	}
	return nil
}

func sanitizeSenderPaths(files, emptyFolders []FileInfo) error {
	for i := range files {
		rawFolder := strings.ReplaceAll(files[i].FolderRemote, "\\", "/")
		folder := filepath.Clean(filepath.FromSlash(rawFolder))
		if utils.HasParentPathComponent(rawFolder) || !filepath.IsLocal(folder) || utils.HasPathComponent(rawFolder, ".ssh") {
			return fmt.Errorf("invalid path detected: %q", files[i].FolderRemote)
		}
		name := files[i].Name
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || filepath.Base(name) != name || !filepath.IsLocal(name) {
			return fmt.Errorf("invalid filename detected: %q", name)
		}
		fullPath := filepath.Join(folder, name)
		if err := utils.ValidFileName(fullPath); err != nil {
			return err
		}
		files[i].FolderRemote = folder
	}

	for i := range emptyFolders {
		rawFolder := strings.ReplaceAll(emptyFolders[i].FolderRemote, "\\", "/")
		folder := filepath.Clean(filepath.FromSlash(rawFolder))
		if utils.HasParentPathComponent(rawFolder) || !filepath.IsLocal(folder) || utils.HasPathComponent(rawFolder, ".ssh") {
			return fmt.Errorf("invalid empty folder path detected: %q", emptyFolders[i].FolderRemote)
		}
		if err := utils.ValidFileName(folder); err != nil {
			return fmt.Errorf("invalid empty folder path %q: %w", emptyFolders[i].FolderRemote, err)
		}
		emptyFolders[i].FolderRemote = folder
	}
	return validateUniqueOutputPaths(files)
}

func validateUniqueOutputPaths(files []FileInfo) error {
	seen := make(map[string]struct{}, len(files))
	for _, file := range files {
		name := filepath.Clean(filepath.Join(file.FolderRemote, file.Name))
		if _, exists := seen[name]; exists {
			return fmt.Errorf("conflicting output path: %q", name)
		}
		seen[name] = struct{}{}
	}
	return nil
}
