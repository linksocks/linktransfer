package utils

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"
)

type CaseSensitivityProbe func(root *os.Root, dir string) (bool, error)
type pathNormalizationProbe func(root *os.Root, dir string) (bool, error)

type OutputPathConflictResolver func(paths []string, conflicts [][]int, resolver *PathCaseResolver) (map[int]string, map[int]bool, error)

const (
	MaxOutputPathBytes      = 4096
	MaxOutputPathComponents = 128
)

type PathCaseResolver struct {
	root               *os.Root
	probe              CaseSensitivityProbe
	normalizationProbe pathNormalizationProbe
	cache              map[string]bool
	normalizationCache map[string]bool
	probeDirectories   map[string]string
	canonicalCache     map[string]string
}

func NewPathCaseResolver(root *os.Root) *PathCaseResolver {
	return newPathCaseResolverWithProbes(root, probeDirectoryCaseSensitivity, probeDirectoryNormalizationInsensitive)
}

func NewPathCaseResolverWithProbe(root *os.Root, probe CaseSensitivityProbe) *PathCaseResolver {
	return newPathCaseResolverWithProbes(root, probe, probeDirectoryNormalizationInsensitive)
}

func newPathCaseResolverWithProbes(root *os.Root, probe CaseSensitivityProbe, normalizationProbe pathNormalizationProbe) *PathCaseResolver {
	if probe == nil {
		probe = probeDirectoryCaseSensitivity
	}
	if normalizationProbe == nil {
		normalizationProbe = probeDirectoryNormalizationInsensitive
	}
	return &PathCaseResolver{
		root:               root,
		probe:              probe,
		normalizationProbe: normalizationProbe,
		cache:              make(map[string]bool),
		normalizationCache: make(map[string]bool),
		probeDirectories:   make(map[string]string),
		canonicalCache:     make(map[string]string),
	}
}

func (r *PathCaseResolver) probeDirectory(dir string) (string, error) {
	probeDir := filepath.Clean(dir)
	if cached, ok := r.probeDirectories[probeDir]; ok {
		return cached, nil
	}
	info, err := r.root.Lstat(probeDir)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("cannot determine path semantics for %q", dir)
		}
		r.probeDirectories[probeDir] = probeDir
		return probeDir, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect directory %q for path semantics: %w", probeDir, err)
	}
	parent := filepath.Dir(probeDir)
	if parent == probeDir {
		return "", fmt.Errorf("no existing parent directory for %q", dir)
	}
	resolved, err := r.probeDirectory(parent)
	if err != nil {
		return "", err
	}
	r.probeDirectories[probeDir] = resolved
	return resolved, nil
}
func (r *PathCaseResolver) IsCaseSensitive(dir string) (bool, error) {
	if r == nil || r.root == nil {
		return false, fmt.Errorf("path case resolver has no filesystem root")
	}
	probeDir, err := r.probeDirectory(dir)
	if err != nil {
		return false, err
	}
	if sensitive, ok := r.cache[probeDir]; ok {
		return sensitive, nil
	}
	sensitive, err := r.probe(r.root, probeDir)
	if err != nil {
		return false, fmt.Errorf("probe path case sensitivity in %q: %w", probeDir, err)
	}
	r.cache[probeDir] = sensitive
	return sensitive, nil
}

// IsNormalizationInsensitive reports whether canonically equivalent Unicode names resolve to the same entry.
func (r *PathCaseResolver) IsNormalizationInsensitive(dir string) (bool, error) {
	if r == nil || r.root == nil {
		return false, fmt.Errorf("path case resolver has no filesystem root")
	}
	probeDir, err := r.probeDirectory(dir)
	if err != nil {
		return false, err
	}
	if insensitive, ok := r.normalizationCache[probeDir]; ok {
		return insensitive, nil
	}
	insensitive, err := r.normalizationProbe(r.root, probeDir)
	if err != nil {
		return false, fmt.Errorf("probe Unicode normalization behavior in %q: %w", probeDir, err)
	}
	r.normalizationCache[probeDir] = insensitive
	return insensitive, nil
}

func validateOutputPathLength(clean string) error {
	if len(clean) > MaxOutputPathBytes {
		return fmt.Errorf("output path exceeds %d bytes", MaxOutputPathBytes)
	}
	if len(strings.Split(clean, string(os.PathSeparator))) > MaxOutputPathComponents {
		return fmt.Errorf("output path exceeds %d components", MaxOutputPathComponents)
	}
	return nil
}

func (r *PathCaseResolver) canonicalizeComponent(parent, part string) (string, error) {
	sensitive, err := r.IsCaseSensitive(parent)
	if err != nil {
		return "", err
	}
	normalizationInsensitive, err := r.IsNormalizationInsensitive(parent)
	if err != nil {
		return "", err
	}
	key := part
	if normalizationInsensitive {
		key = norm.NFD.String(key)
	}
	if !sensitive {
		key = strings.ToUpper(key)
		if normalizationInsensitive {
			key = norm.NFD.String(key)
		}
	}
	return key, nil
}

func (r *PathCaseResolver) Canonicalize(name string) (string, error) {
	clean := filepath.Clean(name)
	if clean == "." {
		return ".", nil
	}
	if !filepath.IsLocal(clean) {
		return "", fmt.Errorf("invalid output path %q", name)
	}
	if err := validateOutputPathLength(clean); err != nil {
		return "", fmt.Errorf("invalid output path %q: %w", name, err)
	}
	if canonical, ok := r.canonicalCache[clean]; ok {
		return canonical, nil
	}
	parts := strings.Split(clean, string(os.PathSeparator))
	canonical := make([]string, 0, len(parts))
	parent := "."
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		key, err := r.canonicalizeComponent(parent, part)
		if err != nil {
			return "", err
		}
		canonical = append(canonical, key)
		parent = filepath.Join(parent, part)
	}
	result := filepath.Join(canonical...)
	r.canonicalCache[clean] = result
	return result, nil
}

func (r *PathCaseResolver) MapPaths(paths []string) ([]string, error) {
	mappedByKey := map[string]string{".": "."}
	mappedPaths := make([]string, len(paths))
	for i, path := range paths {
		clean := filepath.Clean(path)
		if !filepath.IsLocal(clean) {
			return nil, fmt.Errorf("invalid output path %q", path)
		}
		if err := validateOutputPathLength(clean); err != nil {
			return nil, fmt.Errorf("invalid output path %q: %w", path, err)
		}
		if clean == "." {
			mappedPaths[i] = "."
			continue
		}
		parts := strings.Split(clean, string(os.PathSeparator))
		originalPrefix := "."
		canonicalPrefix := "."
		mappedPrefix := "."
		for _, part := range parts {
			if part == "" || part == "." {
				continue
			}
			keyPart, err := r.canonicalizeComponent(originalPrefix, part)
			if err != nil {
				return nil, err
			}
			originalPrefix = filepath.Join(originalPrefix, part)
			canonicalPrefix = filepath.Join(canonicalPrefix, keyPart)
			mapped, exists := mappedByKey[canonicalPrefix]
			if !exists {
				mapped = filepath.Join(mappedPrefix, part)
				mappedByKey[canonicalPrefix] = mapped
			}
			mappedPrefix = mapped
			r.canonicalCache[originalPrefix] = canonicalPrefix
		}
		mappedPaths[i] = mappedPrefix
		r.canonicalCache[clean] = canonicalPrefix
	}
	return mappedPaths, nil
}

func (r *PathCaseResolver) FindFileConflicts(paths []string) ([][]int, error) {
	groupsByPath := make(map[string][]int, len(paths))
	for i, path := range paths {
		key, err := r.Canonicalize(path)
		if err != nil {
			return nil, err
		}
		groupsByPath[key] = append(groupsByPath[key], i)
	}
	var groups [][]int
	for _, indexes := range groupsByPath {
		if len(indexes) > 1 {
			groups = append(groups, indexes)
		}
	}
	sort.Slice(groups, func(i, j int) bool {
		return groups[i][0] < groups[j][0]
	})
	return groups, nil
}

func probeDirectoryNormalizationInsensitive(root *os.Root, dir string) (insensitive bool, resultErr error) {
	target, err := root.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer func() { resultErr = errors.Join(resultErr, target.Close()) }()
	before, err := target.Stat(".")
	if err != nil {
		return false, err
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return false, err
	}
	prefix := ".lt-normalization-probe-" + hex.EncodeToString(token[:])
	composedName := prefix + "\u00e9"
	decomposedName := prefix + "e\u0301"
	first, err := target.OpenFile(composedName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false, err
	}
	if err := first.Close(); err != nil {
		return false, errors.Join(err, target.Remove(composedName))
	}
	second, secondErr := target.OpenFile(decomposedName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	switch {
	case errors.Is(secondErr, os.ErrExist):
		insensitive = true
	case secondErr != nil:
		resultErr = secondErr
	default:
		resultErr = errors.Join(resultErr, second.Close(), target.Remove(decomposedName))
	}
	resultErr = errors.Join(resultErr, target.Remove(composedName))
	resultErr = errors.Join(resultErr, RestoreDirectoryModTime(target, ".", before.ModTime()))
	return insensitive, resultErr
}

// RestoreDirectoryModTime restores a directory timestamp when permitted.
// A writable shared directory may deny timestamp changes to non-owners; that
// permission error does not invalidate the completed directory operation.
// The directory timestamp may remain updated by the entry operations.
func RestoreDirectoryModTime(root *os.Root, path string, modTime time.Time) error {
	err := root.Chtimes(path, time.Time{}, modTime)
	if errors.Is(err, os.ErrPermission) {
		return nil
	}
	return err
}

func probeDirectoryCaseSensitivity(root *os.Root, dir string) (sensitive bool, resultErr error) {
	target, err := root.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer func() {
		resultErr = errors.Join(resultErr, target.Close())
	}()
	before, err := target.Stat(".")
	if err != nil {
		return false, err
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return false, err
	}
	lowerName := ".lt-case-probe-" + hex.EncodeToString(token[:])
	upperName := strings.ToUpper(lowerName)
	lower, err := target.OpenFile(lowerName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false, err
	}
	lowerCloseErr := lower.Close()
	if lowerCloseErr != nil {
		return false, errors.Join(lowerCloseErr, target.Remove(lowerName))
	}
	upper, upperErr := target.OpenFile(upperName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	switch {
	case errors.Is(upperErr, os.ErrExist):
		sensitive = false
	case upperErr != nil:
		resultErr = upperErr
	default:
		sensitive = true
		resultErr = errors.Join(resultErr, upper.Close(), target.Remove(upperName))
	}
	resultErr = errors.Join(resultErr, target.Remove(lowerName))
	resultErr = errors.Join(resultErr, RestoreDirectoryModTime(target, ".", before.ModTime()))
	return sensitive, resultErr
}
