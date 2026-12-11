package croc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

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
		if files[i].Size < 0 {
			return fmt.Errorf("invalid file size for %q: %d", files[i].Name, files[i].Size)
		}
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
	return validateUniqueOutputPaths(files, emptyFolders)
}

func validateCollectedOutputPaths(files, folders []FileInfo) error {
	for _, file := range files {
		if strings.Contains(file.Name, `\`) || strings.Contains(file.FolderRemote, `\`) {
			return fmt.Errorf("output path contains a literal backslash: %q", file.FolderRemote+file.Name)
		}
	}
	for _, folder := range folders {
		if strings.Contains(folder.FolderRemote, `\`) {
			return fmt.Errorf("output path contains a literal backslash: %q", folder.FolderRemote)
		}
	}
	return sanitizeSenderPaths(append([]FileInfo(nil), files...), append([]FileInfo(nil), folders...))
}

func validateWirePaths(files, emptyFolders []FileInfo) error {
	for _, file := range files {
		if !utf8.ValidString(file.Name) || !utf8.ValidString(file.FolderRemote) {
			return fmt.Errorf("output path is not valid UTF-8: %q (pack the containing directory with --zip to preserve original filenames)", filepath.Join(file.FolderRemote, file.Name))
		}
		if file.Mode&os.ModeSymlink != 0 {
			root, err := openSourceRoot(file)
			if err != nil {
				return err
			}
			target, readErr := root.Readlink(file.Name)
			closeErr := root.Close()
			if readErr != nil || closeErr != nil {
				return &FileOperationError{Operation: "read source symlink", Path: filepath.Join(file.FolderSource, file.Name), Err: errors.Join(readErr, closeErr)}
			}
			if !utf8.ValidString(target) {
				return &FileOperationError{Operation: "read source symlink", Path: filepath.Join(file.FolderSource, file.Name), Err: fmt.Errorf("symlink target is not valid UTF-8: %q", target)}
			}
		}
	}
	for _, folder := range emptyFolders {
		if !utf8.ValidString(folder.FolderRemote) {
			return fmt.Errorf("output directory is not valid UTF-8: %q (use --zip to preserve original filenames)", folder.FolderRemote)
		}
	}
	return nil
}

func readSourceSymlinkAt(root *os.Root, name, filename string) (string, error) {
	target, err := root.Readlink(name)
	if err != nil {
		return "", &FileOperationError{Operation: "read source symlink", Path: filename, Err: err}
	}
	if !utf8.ValidString(target) {
		return "", &FileOperationError{Operation: "read source symlink", Path: filename, Err: fmt.Errorf("symlink target is not valid UTF-8: %q", target)}
	}
	return target, nil
}

func readSourceSymlink(filename string) (string, error) {
	target, err := os.Readlink(filename)
	if err != nil {
		return "", &FileOperationError{Operation: "read source symlink", Path: filename, Err: err}
	}
	if !utf8.ValidString(target) {
		return "", &FileOperationError{Operation: "read source symlink", Path: filename, Err: fmt.Errorf("symlink target is not valid UTF-8: %q", target)}
	}
	return target, nil
}

func validateUniqueOutputPaths(files, emptyFolders []FileInfo) error {
	filePaths := make([]string, 0, len(files))
	folderPaths := make([]string, 0, len(emptyFolders))
	for _, file := range files {
		filePaths = append(filePaths, filepath.Join(file.FolderRemote, file.Name))
	}
	for _, folder := range emptyFolders {
		folderPaths = append(folderPaths, folder.FolderRemote)
	}
	return utils.ValidateOutputPaths(filePaths, folderPaths)
}

func fitArchiveRootName(name, suffix string) string {
	const maxComponentBytes = 255
	limit := maxComponentBytes - len(suffix)
	if len(name) > limit {
		for limit > 0 && !utf8.RuneStart(name[limit]) {
			limit--
		}
		name = strings.TrimRight(name[:limit], ". ")
	}
	return name + suffix
}

func countTransferFolders(files, emptyFolders []FileInfo) int {
	folders := make(map[string]struct{})
	add := func(folder string) {
		for folder = filepath.Clean(folder); folder != "." && folder != filepath.Dir(folder); folder = filepath.Dir(folder) {
			if _, exists := folders[folder]; exists {
				break
			}
			folders[folder] = struct{}{}
		}
	}
	for _, file := range files {
		if !file.TempFile {
			add(file.FolderRemote)
		}
	}
	for _, folder := range emptyFolders {
		add(folder.FolderRemote)
	}
	return len(folders)
}
