package croc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

func (c *Client) resolveCaseConflicts() error {
	if c.Options.Stdout {
		return nil
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()

	resolver := utils.NewPathCaseResolverWithProbe(root, c.caseProbe)
	paths := make([]string, 0, len(c.FilesToTransfer))
	indexes := make([]int, 0, len(c.FilesToTransfer))
	for i, file := range c.FilesToTransfer {
		if file.TempFile {
			continue
		}
		paths = append(paths, filepath.Join(file.FolderRemote, file.Name))
		indexes = append(indexes, i)
	}
	groups, err := resolver.FindFileConflicts(paths)
	if err != nil {
		return &FileOperationError{Operation: "inspect output path conflicts", Path: ".", Err: err}
	}

	renamed := make(map[int]string)
	skipped := make(map[int]bool)
	if len(groups) > 0 {
		renamed, skipped, err = c.resolvePathConflictGroups(paths, groups, resolver)
		if err != nil {
			return err
		}
	}
	if len(skipped) > 0 {
		c.mutex.Lock()
		if c.conflictSkipped == nil {
			c.conflictSkipped = make(map[int]struct{})
		}
		for localIndex := range skipped {
			c.conflictSkipped[indexes[localIndex]] = struct{}{}
		}
		c.mutex.Unlock()
		c.numberOfTransferredFiles += len(skipped)
		c.finishedNum += len(skipped)
	}

	activeIndexes := make([]int, 0, len(indexes))
	activePaths := make([]string, 0, len(indexes)+len(c.EmptyFoldersToTransfer))
	for localIndex, fileIndex := range indexes {
		if skipped[localIndex] {
			continue
		}
		path := paths[localIndex]
		if renamedPath, ok := renamed[localIndex]; ok {
			path = renamedPath
		}
		activeIndexes = append(activeIndexes, fileIndex)
		activePaths = append(activePaths, path)
	}
	filePathCount := len(activePaths)
	for _, folder := range c.EmptyFoldersToTransfer {
		activePaths = append(activePaths, folder.FolderRemote)
	}
	mappedPaths, err := resolver.MapPaths(activePaths)
	if err != nil {
		return &FileOperationError{Operation: "map output paths", Path: ".", Err: err}
	}
	for i, fileIndex := range activeIndexes {
		file := c.FilesToTransfer[fileIndex]
		file.FolderRemote = filepath.Dir(mappedPaths[i])
		file.Name = filepath.Base(mappedPaths[i])
		c.FilesToTransfer[fileIndex] = file
	}
	uniqueFolders := make([]FileInfo, 0, len(c.EmptyFoldersToTransfer))
	seenFolders := make(map[string]struct{}, len(c.EmptyFoldersToTransfer))
	for i := range c.EmptyFoldersToTransfer {
		folder := c.EmptyFoldersToTransfer[i]
		folder.FolderRemote = mappedPaths[filePathCount+i]
		if _, exists := seenFolders[folder.FolderRemote]; exists {
			continue
		}
		seenFolders[folder.FolderRemote] = struct{}{}
		uniqueFolders = append(uniqueFolders, folder)
	}
	c.EmptyFoldersToTransfer = uniqueFolders
	activeFiles := make([]FileInfo, 0, len(activeIndexes))
	for _, fileIndex := range activeIndexes {
		activeFiles = append(activeFiles, c.FilesToTransfer[fileIndex])
	}
	c.TotalNumberOfContents = len(c.FilesToTransfer) + len(c.EmptyFoldersToTransfer)
	c.TotalNumberFolders = countTransferFolders(activeFiles, c.EmptyFoldersToTransfer)
	return nil
}
func (c *Client) resolvePathConflictGroups(paths []string, groups [][]int, resolver *utils.PathCaseResolver) (map[int]string, map[int]bool, error) {
	renamed := make(map[int]string)
	skipped := make(map[int]bool)
	if len(groups) == 0 {
		return renamed, skipped, nil
	}

	if c.Options.Overwrite {
		for _, group := range groups {
			for _, index := range group[:len(group)-1] {
				skipped[index] = true
			}
			fmt.Fprintf(os.Stderr, "Path conflict: keeping the later file '%s'.\n", paths[group[len(group)-1]])
		}
		return renamed, skipped, nil
	}

	fmt.Fprintln(os.Stderr, "\nDetected file path conflicts on this case-insensitive destination:")
	for i, group := range groups {
		fmt.Fprintf(os.Stderr, "Conflict group %d:\n", i+1)
		for _, index := range group {
			fmt.Fprintf(os.Stderr, "  %s\n", paths[index])
		}
	}
	fmt.Fprintln(os.Stderr, "Choose for each group: [1] Keep first, [2] Keep last, [r] Rename later files to keep all, [c] Cancel transfer.")

	for groupIndex, group := range groups {
		for {
			input, err := c.readOverwriteInput(fmt.Sprintf("Resolve conflict group %d [1/2/r/c]: ", groupIndex+1))
			if err != nil {
				return nil, nil, &FileOperationError{Operation: "resolve file path conflicts", Path: ".", Err: err}
			}
			switch strings.ToLower(strings.TrimSpace(input)) {
			case "1", "first":
				for _, index := range group[1:] {
					skipped[index] = true
				}
			case "2", "last":
				for _, index := range group[:len(group)-1] {
					skipped[index] = true
				}
			case "r", "rename":
				groupMembers := make(map[int]bool, len(group))
				for _, index := range group {
					groupMembers[index] = true
				}
				for _, index := range group[1:] {
					for {
						oldPath := paths[index]
						newName, err := c.readOverwriteInput(fmt.Sprintf("New filename for '%s' (same directory): ", oldPath))
						if err != nil {
							return nil, nil, &FileOperationError{Operation: "rename conflicting file", Path: oldPath, Err: err}
						}
						newName = strings.TrimSpace(newName)
						if newName == "" || filepath.Base(newName) != newName || !filepath.IsLocal(newName) || utils.IsInternalTransferArtifactName(newName) {
							fmt.Fprintln(os.Stderr, "Enter a valid filename in the same directory.")
							continue
						}
						if err := utils.ValidFileName(newName); err != nil {
							fmt.Fprintf(os.Stderr, "Invalid filename: %v\n", err)
							continue
						}
						candidate := filepath.Join(filepath.Dir(oldPath), newName)
						candidateKey, err := resolver.Canonicalize(candidate)
						if err != nil {
							fmt.Fprintf(os.Stderr, "Could not validate the new filename: %v\n", err)
							continue
						}
						conflict := false
						for otherIndex, otherPath := range paths {
							if otherIndex == index || skipped[otherIndex] {
								continue
							}
							if groupMembers[otherIndex] && otherIndex != group[0] {
								otherPath, ok := renamed[otherIndex]
								if !ok {
									continue
								}
								otherKey, err := resolver.Canonicalize(otherPath)
								if err != nil {
									return nil, nil, err
								}
								if otherKey == candidateKey {
									conflict = true
									break
								}
								continue
							}
							if renamedPath, ok := renamed[otherIndex]; ok {
								otherPath = renamedPath
							}
							otherKey, err := resolver.Canonicalize(otherPath)
							if err != nil {
								return nil, nil, err
							}
							if otherKey == candidateKey {
								conflict = true
								break
							}
						}
						if conflict {
							fmt.Fprintln(os.Stderr, "The new filename still conflicts with another file. Try again.")
							continue
						}
						renamed[index] = candidate
						break
					}
				}
			case "c", "cancel":
				return nil, nil, &FileOperationError{Operation: "resolve file path conflicts", Path: ".", Err: errors.New("cancelled by user")}
			default:
				fmt.Fprintln(os.Stderr, "Enter 1, 2, r or c.")
				continue
			}
			break
		}
	}
	return renamed, skipped, nil
}
