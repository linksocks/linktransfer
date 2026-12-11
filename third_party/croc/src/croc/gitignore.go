package croc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

type scopedIgnore struct {
	dir      string
	patterns []ignorePattern
}

type ignoreContext struct {
	scopes     []scopedIgnore
	ignored    bool
	ignoreCase bool
}

func compileScopedIgnore(data []byte, ignoreCase ...bool) []ignorePattern {
	var patterns []ignorePattern
	for _, line := range strings.Split(string(data), "\n") {
		if pattern, ok := parseIgnorePattern(line); ok {
			if len(ignoreCase) > 0 && ignoreCase[0] {
				for i, part := range pattern.parts {
					if part == nil {
						continue
					}
					folded, err := regexp.Compile("(?i)" + part.String())
					if err == nil {
						pattern.parts[i] = folded
					}
				}
			}
			patterns = append(patterns, pattern)
		}
	}
	return patterns
}

func (c ignoreContext) matches(pathName string, isDir bool) (bool, error) {
	if c.ignored {
		return true, nil
	}
	ignored := false
	for _, scope := range c.scopes {
		relativePath, err := filepath.Rel(scope.dir, pathName)
		if err != nil {
			return false, err
		}
		parts := strings.Split(filepath.ToSlash(relativePath), "/")
		for _, pattern := range scope.patterns {
			if pattern.matches(parts, isDir) {
				ignored = !pattern.include
			}
		}
	}
	return ignored, nil
}

type gitIgnoreCollector struct {
	directories map[string]ignoreContext
}

// A worktree's .git marker can be a directory or a gitfile pointing to
// repository metadata elsewhere. A plain file named .git is not a boundary.
func gitRepositoryRoot(dir string) (bool, error) {
	gitDir := filepath.Join(dir, ".git")
	info, err := os.Stat(gitDir)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() || info.Size() > 64*1024 {
			return false, nil
		}
		data, err := os.ReadFile(gitDir)
		if err != nil {
			return false, err
		}
		line := strings.TrimRight(string(data), "\r\n")
		target, ok := strings.CutPrefix(line, "gitdir: ")
		if !ok || target == "" || strings.ContainsAny(target, "\r\n\x00") {
			return false, nil
		}
		gitDir = target
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(dir, gitDir)
		}
	}
	info, err = os.Stat(gitDir)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, nil
	}
	head, err := os.Stat(filepath.Join(gitDir, "HEAD"))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !head.Mode().IsRegular() {
		return false, nil
	}
	commonDir := gitDir
	commonPath := filepath.Join(gitDir, "commondir")
	commonInfo, err := os.Stat(commonPath)
	if err == nil {
		if !commonInfo.Mode().IsRegular() || commonInfo.Size() > 64*1024 {
			return false, nil
		}
		data, err := os.ReadFile(commonPath)
		if err != nil {
			return false, err
		}
		commonDir = strings.TrimRight(string(data), "\r\n")
		if commonDir == "" || strings.ContainsAny(commonDir, "\r\n\x00") {
			return false, nil
		}
		if !filepath.IsAbs(commonDir) {
			commonDir = filepath.Join(gitDir, commonDir)
		}
	} else if !os.IsNotExist(err) {
		return false, err
	}
	for _, name := range []string{"objects", "refs"} {
		info, err := os.Stat(filepath.Join(commonDir, name))
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, nil
		}
	}
	return true, nil
}

func isGitMetadataComponent(pathName string, info os.FileInfo) (bool, error) {
	parent := filepath.Dir(pathName)
	markerInfo, err := os.Lstat(filepath.Join(parent, ".git"))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info == nil {
		info, err = os.Lstat(pathName)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	if !os.SameFile(info, markerInfo) {
		return false, nil
	}
	return gitRepositoryRoot(parent)
}

func isGitMetadataPath(pathName string, info os.FileInfo) (bool, error) {
	absolutePath, err := filepath.Abs(pathName)
	if err != nil {
		return false, err
	}
	for current := absolutePath; ; current = filepath.Dir(current) {
		if strings.EqualFold(filepath.Base(current), ".git") {
			currentInfo := info
			if current != absolutePath {
				currentInfo = nil
			}
			metadata, err := isGitMetadataComponent(current, currentInfo)
			if err != nil || metadata {
				return metadata, err
			}
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
	}
	return false, nil
}
func gitCoreIgnoreCase(dir string) (bool, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return false, nil
	}
	output, err := exec.Command(git, "-C", dir, "config", "--bool", "--get", "core.ignoreCase").Output()
	if err == nil {
		return strings.TrimSpace(string(output)) == "true", nil
	}
	if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("read Git core.ignoreCase in %s: %w", dir, err)
}

func (c *gitIgnoreCollector) directory(dir string) (ignoreContext, error) {
	if cached, ok := c.directories[dir]; ok {
		return cached, nil
	}

	var current ignoreContext
	boundary, err := gitRepositoryRoot(dir)
	if err != nil {
		return current, err
	}
	parent := filepath.Dir(dir)
	if parent != dir {
		parentContext, err := c.directory(parent)
		if err != nil {
			return current, err
		}
		ignored, err := parentContext.matches(dir, true)
		if err != nil {
			return current, err
		}
		if ignored {
			current = ignoreContext{ignored: true, ignoreCase: parentContext.ignoreCase}
		} else if boundary {
			current.ignoreCase, err = gitCoreIgnoreCase(dir)
			if err != nil {
				return current, err
			}
		} else {
			current = ignoreContext{scopes: parentContext.scopes, ignoreCase: parentContext.ignoreCase}
		}
	} else if boundary {
		current.ignoreCase, err = gitCoreIgnoreCase(dir)
		if err != nil {
			return current, err
		}
	}
	if !current.ignored {
		ignorePath := filepath.Join(dir, ".gitignore")
		info, err := os.Lstat(ignorePath)
		switch {
		case err == nil && info.Mode().IsRegular():
			data, err := os.ReadFile(ignorePath)
			if err != nil {
				return current, fmt.Errorf("read %s: %w", ignorePath, err)
			}
			current.scopes = append(append([]scopedIgnore(nil), current.scopes...), scopedIgnore{
				dir: dir, patterns: compileScopedIgnore(data, current.ignoreCase),
			})
		case err != nil && !os.IsNotExist(err):
			return current, fmt.Errorf("inspect %s: %w", ignorePath, err)
		}
	}
	c.directories[dir] = current
	return current, nil
}
func collectGitIgnoredPaths(ctx context.Context, paths []string) (map[string]bool, error) {
	collector := gitIgnoreCollector{directories: make(map[string]ignoreContext)}
	ignoredPaths := make(map[string]bool)
	for _, pathName := range paths {
		absolutePath, err := filepath.Abs(pathName)
		if err != nil {
			return nil, err
		}
		rootInfo, err := os.Lstat(absolutePath)
		if err != nil {
			return nil, err
		}
		err = walkSourcePath(ctx, absolutePath, rootInfo, func(pathName string, info, parentInfo os.FileInfo, emptyDirectory bool) error {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			metadata, err := isGitMetadataPath(pathName, info)
			if err != nil {
				return err
			}
			if metadata {
				ignoredPaths[pathName] = true
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if info.IsDir() {
				current, err := collector.directory(pathName)
				if err != nil {
					return err
				}
				if current.ignored {
					ignoredPaths[pathName] = true
					return filepath.SkipDir
				}
				return nil
			}
			parent, err := collector.directory(filepath.Dir(pathName))
			if err != nil {
				return err
			}
			ignored, err := parent.matches(pathName, false)
			if err != nil {
				return err
			}
			if ignored {
				ignoredPaths[pathName] = true
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return ignoredPaths, nil
}
