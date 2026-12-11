package croc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

const reservationPrefix = utils.TransferReservationPrefix
const reservationSuffix = utils.TransferReservationSuffix
const reservationMagic = "linktransfer destination reservation v1\n"
const createdDirMarkerPrefix = ".lt-lease-v1-dir-"
const createdDirMarkerMagic = "linktransfer created destination directory v1\n"
const maxReservationBytes int64 = 64 << 20

type reservedDestination struct {
	Name         []byte `json:"name"`
	Directory    bool   `json:"directory,omitempty"`
	CreatedToken string `json:"created,omitempty"`
}

type directoryLease struct {
	file    *os.File
	name    string
	parent  string
	info    os.FileInfo
	paths   map[string]bool
	created map[string]string
}

type createdDestinationDirectory struct {
	info   os.FileInfo
	token  string
	marker string
}

type destinationLease struct {
	root            *os.Root
	directories     map[string]*directoryLease
	created         map[string]createdDestinationDirectory
	preserve        map[string]bool
	reservedParents map[string]struct{}
	committed       bool
	caseProbe       utils.CaseSensitivityProbe
}

type destinationGroup struct {
	key    string
	parent string
	paths  map[string]bool
}

func isReservationName(name string) bool {
	return utils.IsTransferReservationName(name)
}

// Group reservations by the physical parent directory, not by an absolute
// pathname. A bind mount can expose the same parent under a different name.
func destinationGroups(root *os.Root, files, folders []string, probe utils.CaseSensitivityProbe) (map[string]destinationGroup, error) {
	resolver := utils.NewPathCaseResolverWithProbe(root, probe)
	groups := make(map[string]destinationGroup)
	add := func(name string, directory bool) error {
		if !filepath.IsLocal(name) {
			return fmt.Errorf("invalid destination reservation: %q", name)
		}
		name = filepath.Clean(name)
		if name == "." && !directory {
			return fmt.Errorf("invalid destination reservation: %q", name)
		}
		for name != "." {
			parent, base := filepath.Dir(name), filepath.Base(name)
			if utils.IsInternalTransferArtifactName(base) {
				return fmt.Errorf("output path uses a reserved transfer name: %q", name)
			}
			canonical, err := resolver.Canonicalize(name)
			if err != nil {
				return err
			}
			parentKey, childKey := filepath.Dir(canonical), filepath.Base(canonical)
			group, ok := groups[parentKey]
			if !ok {
				group = destinationGroup{key: parentKey, parent: parent, paths: make(map[string]bool)}
			}
			if previous, exists := group.paths[childKey]; exists {
				if previous != directory || !directory {
					return fmt.Errorf("conflicting output path: %q", name)
				}
			}
			group.paths[childKey] = directory
			groups[parentKey] = group
			name, directory = parent, true
		}
		return nil
	}
	for _, name := range files {
		if err := add(name, false); err != nil {
			return nil, err
		}
	}
	for _, name := range folders {
		if err := add(name, true); err != nil {
			return nil, err
		}
	}
	return groups, nil
}
func waitReservationLock(ctx context.Context, file *os.File) error {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ok, err := tryReservationFileLock(file)
		if err != nil || ok {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func validateReservationRecords(records []reservedDestination) error {
	if records == nil {
		return fmt.Errorf("reservation record must contain a JSON array")
	}
	for i, record := range records {
		name := string(record.Name)
		if name == "" || name == "." || name == ".." || len(name) > 4096 || strings.IndexByte(name, 0) >= 0 || strings.ContainsAny(name, `/\\`) || !filepath.IsLocal(name) || utils.ValidFileName(name) != nil || utils.IsInternalTransferArtifactName(name) {
			return fmt.Errorf("invalid reservation entry name at index %d", i)
		}
		if record.CreatedToken != "" {
			if !record.Directory || len(record.CreatedToken) != 32 {
				return fmt.Errorf("invalid created-directory token at reservation record %d", i)
			}
			if _, err := hex.DecodeString(record.CreatedToken); err != nil {
				return fmt.Errorf("invalid created-directory token at reservation record %d", i)
			}
		}
	}
	return nil
}

// Lease records are shared-readable so transfers owned by different users can
// inspect active reservations. The leading byte is reserved for the Windows lock.
func readReservation(file *os.File) ([]reservedDestination, bool, error) {
	if _, err := file.Seek(1, io.SeekStart); err != nil {
		return nil, false, err
	}
	header := make([]byte, len(reservationMagic))
	if _, err := io.ReadFull(file, header); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if string(header) != reservationMagic {
		return nil, false, nil
	}
	info, err := file.Stat()
	if err != nil {
		return nil, true, err
	}
	if info.Size() > maxReservationBytes {
		return nil, true, fmt.Errorf("reservation record exceeds %d bytes", maxReservationBytes)
	}
	remainingLimit := maxReservationBytes - 1 - int64(len(header))
	payload, err := io.ReadAll(io.LimitReader(file, remainingLimit+1))
	if err != nil {
		return nil, true, err
	}
	if int64(len(payload)) > remainingLimit {
		return nil, true, fmt.Errorf("reservation record exceeds %d bytes", maxReservationBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	var records []reservedDestination
	if err := decoder.Decode(&records); err != nil {
		return nil, true, err
	}
	if err := validateReservationRecords(records); err != nil {
		return nil, true, err
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, true, fmt.Errorf("reservation record contains trailing JSON data")
		}
		return nil, true, err
	}
	return records, true, nil
}
func isInternalReservation(path string, info, expectedParent os.FileInfo) bool {
	if !info.Mode().IsRegular() || !isReservationName(info.Name()) {
		return false
	}
	parentRoot, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return false
	}
	defer parentRoot.Close()
	parentInfo, err := parentRoot.Stat(".")
	if err != nil || (expectedParent != nil && !os.SameFile(expectedParent, parentInfo)) {
		return false
	}
	file, err := parentRoot.Open(filepath.Base(path))
	if err != nil {
		return false
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return false
	}
	_, recognized, err := readReservation(file)
	return recognized && err == nil
}

func removeReservation(dir *os.Root, name string, expected os.FileInfo) error {
	actual, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if expected == nil || !os.SameFile(actual, expected) {
		return fmt.Errorf("reservation file changed: %q", name)
	}
	return dir.Remove(name)
}

func reservationRecordSize(name string, directory bool, token string) int64 {
	size := int64(11 + base64.StdEncoding.EncodedLen(len(name)))
	if directory {
		size += 17
	}
	if token != "" {
		size += 13 + int64(len(token))
	}
	return size
}

func validateReservationSize(paths map[string]bool, created map[string]string) error {
	total := int64(1 + len(reservationMagic) + 2)
	recordCount := 0
	add := func(name string, directory bool, token string) error {
		if recordCount > 0 {
			total++
		}
		total += reservationRecordSize(name, directory, token)
		recordCount++
		if total > maxReservationBytes {
			return fmt.Errorf("reservation record exceeds %d bytes", maxReservationBytes)
		}
		return nil
	}
	for name, directory := range paths {
		if err := add(name, directory, ""); err != nil {
			return err
		}
	}
	for name, token := range created {
		if err := add(name, true, token); err != nil {
			return err
		}
	}
	return nil
}

func writeDirectoryLease(file *os.File, paths map[string]bool, created map[string]string) error {
	if err := validateReservationSize(paths, created); err != nil {
		return err
	}
	records := make([]reservedDestination, 0, len(paths)+len(created))
	for name, directory := range paths {
		records = append(records, reservedDestination{Name: []byte(name), Directory: directory})
	}
	for name, token := range created {
		records = append(records, reservedDestination{Name: []byte(name), Directory: true, CreatedToken: token})
	}
	sort.Slice(records, func(i, j int) bool {
		if string(records[i].Name) != string(records[j].Name) {
			return string(records[i].Name) < string(records[j].Name)
		}
		return records[i].CreatedToken < records[j].CreatedToken
	})
	data, err := json.Marshal(records)
	if err != nil {
		return err
	}
	if int64(1+len(reservationMagic)+len(data)) > maxReservationBytes {
		return fmt.Errorf("reservation record exceeds %d bytes", maxReservationBytes)
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() <= 1 {
		if err := file.Truncate(1); err != nil {
			return err
		}
		if _, err := file.Seek(1, io.SeekStart); err != nil {
			return err
		}
		if _, err := file.Write([]byte(reservationMagic)); err != nil {
			return err
		}
	} else {
		if _, err := file.Seek(1, io.SeekStart); err != nil {
			return err
		}
		header := make([]byte, len(reservationMagic))
		if _, err := io.ReadFull(file, header); err != nil || string(header) != reservationMagic {
			return errors.Join(fmt.Errorf("reservation header is invalid"), err)
		}
	}
	if err := file.Truncate(int64(1 + len(reservationMagic))); err != nil {
		return err
	}
	if _, err := file.Seek(int64(1+len(reservationMagic)), io.SeekStart); err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Truncate(int64(1 + len(reservationMagic) + len(data))); err != nil {
		return err
	}
	return file.Sync()
}

func readCreatedDirectoryMarker(dir *os.Root, token string) (string, bool, error) {
	name := createdDirMarkerPrefix + token
	info, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, nil
	}
	file, err := dir.Open(name)
	if err != nil {
		return "", false, err
	}
	actual, statErr := file.Stat()
	if statErr != nil || !os.SameFile(info, actual) {
		return "", false, errors.Join(fmt.Errorf("directory marker changed: %q", name), statErr, file.Close())
	}
	data, readErr := io.ReadAll(io.LimitReader(file, 256))
	closeErr := file.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return "", false, err
	}
	if string(data) != createdDirMarkerMagic+token+"\n" {
		return "", false, nil
	}
	return name, true, nil
}

func createCreatedDirectoryMarker(root *os.Root, name, token string, expected os.FileInfo) (createdDestinationDirectory, error) {
	if expected == nil || !expected.IsDir() || expected.Mode()&os.ModeSymlink != 0 {
		return createdDestinationDirectory{}, fmt.Errorf("created destination directory identity is unavailable: %q", name)
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return createdDestinationDirectory{}, err
	}
	defer dir.Close()
	dirInfo, err := dir.Stat(".")
	if err != nil || !os.SameFile(expected, dirInfo) {
		return createdDestinationDirectory{}, errors.Join(fmt.Errorf("created destination directory changed before marker creation: %q", name), err)
	}
	marker := createdDirMarkerPrefix + token
	file, err := dir.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return createdDestinationDirectory{}, err
	}
	if err := file.Chmod(0o644); err != nil {
		return createdDestinationDirectory{}, errors.Join(err, file.Close())
	}
	_, writeErr := io.WriteString(file, createdDirMarkerMagic+token+"\n")
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return createdDestinationDirectory{}, err
	}
	info, err := root.Lstat(name)
	if err != nil || !info.IsDir() || !os.SameFile(expected, info) {
		return createdDestinationDirectory{}, errors.Join(fmt.Errorf("created destination changed: %q", name), err)
	}
	return createdDestinationDirectory{info: info, token: token, marker: marker}, nil
}
func reclaimCreatedDirectories(ctx context.Context, parent *os.Root, records []reservedDestination) error {
	for _, record := range records {
		if record.CreatedToken == "" {
			continue
		}
		name := string(record.Name)
		info, err := parent.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			continue
		}
		child, err := parent.OpenRoot(name)
		if err != nil {
			return err
		}
		release, err := lockReservationDirectory(ctx, child)
		if err != nil {
			return errors.Join(err, child.Close())
		}
		dirInfo, err := child.Stat(".")
		if err != nil {
			return errors.Join(err, release(), child.Close())
		}
		occupied, err := occupiedDestinations(ctx, child, nil, nil)
		if err != nil {
			restoreErr := utils.RestoreDirectoryModTime(child, ".", dirInfo.ModTime())
			return errors.Join(err, restoreErr, release(), child.Close())
		}
		if len(occupied) > 0 {
			restoreErr := utils.RestoreDirectoryModTime(child, ".", dirInfo.ModTime())
			if err := errors.Join(restoreErr, release(), child.Close()); err != nil {
				return err
			}
			continue
		}
		marker, found, err := readCreatedDirectoryMarker(child, record.CreatedToken)
		if err != nil {
			restoreErr := utils.RestoreDirectoryModTime(child, ".", dirInfo.ModTime())
			return errors.Join(err, restoreErr, release(), child.Close())
		}
		if !found {
			restoreErr := utils.RestoreDirectoryModTime(child, ".", dirInfo.ModTime())
			if err := errors.Join(restoreErr, release(), child.Close()); err != nil {
				return err
			}
			continue
		}
		entryFile, err := child.Open(".")
		if err != nil {
			restoreErr := utils.RestoreDirectoryModTime(child, ".", dirInfo.ModTime())
			return errors.Join(err, restoreErr, release(), child.Close())
		}
		entries, readErr := entryFile.ReadDir(-1)
		readErr = errors.Join(readErr, entryFile.Close())
		if readErr != nil {
			restoreErr := utils.RestoreDirectoryModTime(child, ".", dirInfo.ModTime())
			return errors.Join(readErr, restoreErr, release(), child.Close())
		}
		markerPresent := false
		for _, entry := range entries {
			if entry.Name() == marker {
				markerPresent = true
				break
			}
		}
		if !markerPresent {
			restoreErr := utils.RestoreDirectoryModTime(child, ".", dirInfo.ModTime())
			if err := errors.Join(restoreErr, release(), child.Close()); err != nil {
				return err
			}
			continue
		}
		if len(entries) != 1 {
			if err := child.Remove(marker); err != nil {
				restoreErr := utils.RestoreDirectoryModTime(child, ".", dirInfo.ModTime())
				return errors.Join(err, restoreErr, release(), child.Close())
			}
			restoreErr := utils.RestoreDirectoryModTime(child, ".", dirInfo.ModTime())
			if err := errors.Join(restoreErr, release(), child.Close()); err != nil {
				return err
			}
			continue
		}
		if err := child.Remove(marker); err != nil {
			restoreErr := utils.RestoreDirectoryModTime(child, ".", dirInfo.ModTime())
			return errors.Join(err, restoreErr, release(), child.Close())
		}
		if err := errors.Join(release(), child.Close()); err != nil {
			return err
		}
		current, err := parent.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !os.SameFile(info, current) || !current.IsDir() {
			continue
		}
		parentInfo, err := parent.Stat(".")
		if err != nil {
			return err
		}
		if err := parent.Remove(name); err != nil {
			return err
		}
		if err := utils.RestoreDirectoryModTime(parent, ".", parentInfo.ModTime()); err != nil {
			return err
		}
	}
	return nil
}

func occupiedDestinations(ctx context.Context, dir *os.Root, own *directoryLease, probe utils.CaseSensitivityProbe) (map[string]bool, error) {
	d, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	entries, err := d.ReadDir(-1)
	err = errors.Join(err, d.Close())
	if err != nil {
		return nil, err
	}
	occupied := make(map[string]bool)
	resolver := utils.NewPathCaseResolverWithProbe(dir, probe)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		if !isReservationName(name) || (own != nil && name == own.name) {
			continue
		}
		info, err := dir.Lstat(name)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		file, err := dir.Open(name)
		if err != nil {
			return nil, err
		}
		actual, err := file.Stat()
		if err != nil || !os.SameFile(info, actual) {
			return nil, errors.Join(fmt.Errorf("reservation file changed: %q", name), err, file.Close())
		}
		records, recognized, readErr := readReservation(file)
		if !recognized {
			if err := errors.Join(readErr, file.Close()); err != nil {
				return nil, err
			}
			continue
		}
		free, err := tryReservationFileLock(file)
		closeErr := file.Close()
		if err := errors.Join(err, closeErr); err != nil {
			return nil, err
		}
		if free {
			if err := reclaimCreatedDirectories(ctx, dir, records); err != nil {
				return nil, err
			}
			if err := removeReservation(dir, name, info); err != nil {
				return nil, err
			}
			continue
		}
		if readErr != nil {
			return nil, fmt.Errorf("read active destination reservation: %w", readErr)
		}
		for _, record := range records {
			key, err := resolver.Canonicalize(string(record.Name))
			if err != nil {
				return nil, err
			}
			if previous, ok := occupied[key]; !ok || previous {
				occupied[key] = record.Directory
			}
		}
	}
	return occupied, nil
}

func newDirectoryLease(dir *os.Root, parent string, paths map[string]bool, created map[string]string) (*directoryLease, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	name := reservationPrefix + hex.EncodeToString(random[:]) + reservationSuffix
	file, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0o644); err != nil {
		return nil, errors.Join(err, file.Close(), dir.Remove(name))
	}
	info, err := file.Stat()
	if err != nil {
		return nil, errors.Join(err, file.Close(), dir.Remove(name))
	}
	cleanup := func(err error) error {
		return errors.Join(err, file.Close(), removeReservation(dir, name, info))
	}
	if _, err := file.Write([]byte{0}); err != nil {
		return nil, cleanup(err)
	}
	if err := writeDirectoryLease(file, paths, created); err != nil {
		return nil, cleanup(err)
	}
	ok, err := tryReservationFileLock(file)
	if err != nil {
		return nil, cleanup(err)
	}
	if !ok {
		return nil, cleanup(fmt.Errorf("could not acquire new destination reservation"))
	}
	createdCopy := make(map[string]string, len(created))
	for child, token := range created {
		createdCopy[child] = token
	}
	return &directoryLease{file: file, name: name, parent: parent, info: info, paths: paths, created: createdCopy}, nil
}

func (l *destinationLease) createDestinationDirectory(ctx context.Context, name string) (os.FileInfo, error) {
	parent := filepath.Dir(name)
	childName := filepath.Base(name)
	resolver := utils.NewPathCaseResolverWithProbe(l.root, l.caseProbe)
	parentKey, err := resolver.Canonicalize(parent)
	if err != nil {
		return nil, err
	}
	parentLease := l.directories[parentKey]
	if parentLease == nil {
		return nil, fmt.Errorf("missing parent destination reservation: %q", parent)
	}
	parent = parentLease.parent
	name = filepath.Join(parent, childName)
	parentDir, err := l.root.OpenRoot(parent)
	if err != nil {
		return nil, fmt.Errorf("open parent destination directory %q: %w", parent, err)
	}
	release, err := lockReservationDirectory(ctx, parentDir)
	if err != nil {
		return nil, errors.Join(err, parentDir.Close())
	}
	parentInfo, err := parentDir.Stat(".")
	if err != nil {
		return nil, errors.Join(err, release(), parentDir.Close())
	}
	restore := func() error {
		return errors.Join(utils.RestoreDirectoryModTime(parentDir, ".", parentInfo.ModTime()), release(), parentDir.Close())
	}
	if info, err := parentDir.Lstat(childName); err == nil {
		return info, errors.Join(restore())
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errors.Join(err, restore())
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, errors.Join(err, restore())
	}
	token := hex.EncodeToString(random[:])
	created := make(map[string]string, len(parentLease.created)+1)
	for child, existingToken := range parentLease.created {
		created[child] = existingToken
	}
	created[childName] = token
	if err := writeDirectoryLease(parentLease.file, parentLease.paths, created); err != nil {
		return nil, errors.Join(err, restore())
	}
	parentLease.created = created
	if err := parentDir.Mkdir(childName, os.ModePerm); err != nil {
		delete(parentLease.created, childName)
		recordErr := writeDirectoryLease(parentLease.file, parentLease.paths, parentLease.created)
		if errors.Is(err, os.ErrExist) {
			info, statErr := parentDir.Lstat(childName)
			return info, errors.Join(recordErr, statErr, restore())
		}
		return nil, errors.Join(err, recordErr, restore())
	}
	createdInfo, statErr := parentDir.Lstat(childName)
	if statErr != nil || !createdInfo.IsDir() || createdInfo.Mode()&os.ModeSymlink != 0 {
		delete(parentLease.created, childName)
		recordErr := writeDirectoryLease(parentLease.file, parentLease.paths, parentLease.created)
		return nil, errors.Join(fmt.Errorf("inspect created destination directory %q", name), statErr, recordErr, restore())
	}
	createdDirectory, err := createCreatedDirectoryMarker(l.root, name, token, createdInfo)
	if err != nil {
		err = fmt.Errorf("create marker for destination directory %q: %w", name, err)
		if current, currentErr := parentDir.Lstat(childName); currentErr == nil && os.SameFile(createdInfo, current) {
			err = errors.Join(err, parentDir.Remove(childName))
		} else if currentErr != nil && !errors.Is(currentErr, os.ErrNotExist) {
			err = errors.Join(err, currentErr)
		}
		delete(parentLease.created, childName)
		recordErr := writeDirectoryLease(parentLease.file, parentLease.paths, parentLease.created)
		return nil, errors.Join(err, recordErr, restore())
	}
	l.created[name] = createdDirectory
	return createdDirectory.info, errors.Join(restore())
}

func (l *destinationLease) reserveDirectory(ctx context.Context, key, name string, dir *os.Root, paths map[string]bool) (err error) {
	release, err := lockReservationDirectory(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	info, err := dir.Stat(".")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, utils.RestoreDirectoryModTime(dir, ".", info.ModTime())) }()
	old := l.directories[key]
	if old != nil {
		actual, err := dir.Lstat(old.name)
		if err != nil || !os.SameFile(old.info, actual) {
			return errors.Join(fmt.Errorf("destination reservation changed: %q", name), err)
		}
	}
	occupied, err := occupiedDestinations(ctx, dir, old, l.caseProbe)
	if err != nil {
		return err
	}
	for child, directory := range paths {
		if otherDir, exists := occupied[child]; exists && (!directory || !otherDir) {
			return fmt.Errorf("destination is reserved by another transfer: %q", filepath.Join(name, child))
		}
	}
	combined := make(map[string]bool, len(paths))
	created := make(map[string]string)
	if old != nil {
		for child, directory := range old.paths {
			combined[child] = directory
		}
		for child, token := range old.created {
			created[child] = token
		}
	}
	for child, directory := range paths {
		if previous, exists := combined[child]; exists && previous != directory {
			return fmt.Errorf("conflicting output path: %q", filepath.Join(name, child))
		}
		combined[child] = directory
	}
	if old != nil && len(combined) == len(old.paths) {
		return nil
	}
	next, err := newDirectoryLease(dir, name, combined, created)
	if err != nil {
		return err
	}
	l.directories[key] = next
	if old != nil {
		return old.release(dir)
	}
	return nil
}

func (l *directoryLease) release(dir *os.Root) error {
	if err := l.file.Close(); err != nil {
		return err
	}
	return removeReservation(dir, l.name, l.info)
}

func sortDestinationGroups(groups []destinationGroup) {
	depth := func(parent string) int {
		parent = filepath.Clean(parent)
		if parent == "." {
			return 0
		}
		return strings.Count(parent, string(os.PathSeparator)) + 1
	}
	sort.Slice(groups, func(i, j int) bool {
		a, b := groups[i].parent, groups[j].parent
		if depth(a) != depth(b) {
			return depth(a) < depth(b)
		}
		if a != b {
			return a < b
		}
		return groups[i].key < groups[j].key
	})
}

func (l *destinationLease) reserve(ctx context.Context, files, folders []string) (err error) {
	if len(files) == 0 && len(folders) == 0 {
		return nil
	}
	if l.root == nil {
		l.root, err = os.OpenRoot(".")
		if err != nil {
			return err
		}
		l.directories = make(map[string]*directoryLease)
		l.created = make(map[string]createdDestinationDirectory)
		l.preserve = make(map[string]bool)
		l.reservedParents = make(map[string]struct{})
	}
	success := false
	defer func() {
		if !success {
			err = errors.Join(err, l.Close())
		}
	}()
	groups, err := destinationGroups(l.root, files, folders, l.caseProbe)
	if err != nil {
		return err
	}
	if len(groups) == 0 {
		success = true
		return nil
	}
	for _, folder := range folders {
		folder = filepath.Clean(folder)
		if folder != "." {
			l.preserve[folder] = true
		}
	}
	directories := make([]destinationGroup, 0, len(groups))
	for _, group := range groups {
		directories = append(directories, group)
	}
	sortDestinationGroups(directories)
	if l.reservedParents == nil {
		l.reservedParents = make(map[string]struct{})
	}
	for _, group := range directories {
		if group.parent != "." {
			l.reservedParents[group.parent] = struct{}{}
		}
	}
	for _, group := range directories {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := group.parent
		old := l.directories[group.key]
		if old != nil {
			name = old.parent
		}
		if name != "." {
			info, err := l.root.Lstat(name)
			if errors.Is(err, os.ErrNotExist) {
				info, err = l.createDestinationDirectory(ctx, name)
			}
			if err != nil {
				return err
			}
			if !info.IsDir() {
				return fmt.Errorf("destination directory changed: %q", name)
			}
		}
		dir, err := l.root.OpenRoot(name)
		if err != nil {
			return fmt.Errorf("open destination reservation directory %q: %w", name, err)
		}
		err = errors.Join(l.reserveDirectory(ctx, group.key, name, dir, group.paths), dir.Close())
		if err != nil {
			return err
		}
	}
	success = true
	return nil
}

func (l *destinationLease) commit() {
	if l != nil {
		l.committed = true
	}
}

func findCreatedDirectoryMarker(dir *os.Root) (string, bool, error) {
	entriesFile, err := dir.Open(".")
	if err != nil {
		return "", false, err
	}
	entries, readErr := entriesFile.ReadDir(-1)
	closeErr := entriesFile.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return "", false, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, createdDirMarkerPrefix) {
			continue
		}
		token := strings.TrimPrefix(name, createdDirMarkerPrefix)
		if token == "" {
			continue
		}
		marker, found, err := readCreatedDirectoryMarker(dir, token)
		if err != nil {
			return "", false, err
		}
		if found {
			return marker, true, nil
		}
	}
	return "", false, nil
}

func (l *destinationLease) rollbackCreatedDirectories() error {
	if l == nil || l.root == nil {
		return nil
	}
	nameSet := make(map[string]struct{}, len(l.created)+len(l.reservedParents)+len(l.preserve))
	for name := range l.created {
		nameSet[name] = struct{}{}
	}
	for name := range l.reservedParents {
		nameSet[name] = struct{}{}
	}
	for name := range l.preserve {
		nameSet[name] = struct{}{}
	}
	names := make([]string, 0, len(nameSet))
	for name := range nameSet {
		if name != "" && name != "." {
			names = append(names, name)
		}
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := strings.Count(filepath.Clean(names[i]), string(os.PathSeparator)), strings.Count(filepath.Clean(names[j]), string(os.PathSeparator))
		if a != b {
			return a > b
		}
		return names[i] > names[j]
	})
	var result error
	for _, name := range names {
		created, owned := l.created[name]
		cleanupErr := func() (cleanupErr error) {
			parent := filepath.Dir(name)
			child := filepath.Base(name)
			parentDir, err := l.root.OpenRoot(parent)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			defer func() {
				cleanupErr = errors.Join(cleanupErr, parentDir.Close())
			}()
			lockCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			release, err := lockReservationDirectory(lockCtx, parentDir)
			cancel()
			if err != nil {
				return err
			}
			defer func() {
				cleanupErr = errors.Join(cleanupErr, release())
			}()
			parentInfo, err := parentDir.Stat(".")
			if err != nil {
				return err
			}
			defer func() {
				cleanupErr = errors.Join(cleanupErr, utils.RestoreDirectoryModTime(parentDir, ".", parentInfo.ModTime()))
			}()
			occupied, err := occupiedDestinations(context.Background(), parentDir, nil, l.caseProbe)
			if err != nil {
				return err
			}
			resolver := utils.NewPathCaseResolverWithProbe(parentDir, l.caseProbe)
			childKey, err := resolver.Canonicalize(child)
			if err != nil {
				return err
			}
			_, reserved := occupied[childKey]
			actual, err := parentDir.Lstat(child)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !actual.IsDir() || (owned && !os.SameFile(created.info, actual)) {
				return nil
			}
			dir, err := parentDir.OpenRoot(child)
			if err != nil {
				return err
			}
			dirOpen := true
			defer func() {
				if dirOpen {
					cleanupErr = errors.Join(cleanupErr, dir.Close())
				}
			}()
			var marker string
			var found bool
			if owned {
				marker, found, err = readCreatedDirectoryMarker(dir, created.token)
			} else {
				marker, found, err = findCreatedDirectoryMarker(dir)
			}
			if err != nil || !found {
				return err
			}
			dirInfo, err := dir.Stat(".")
			if err != nil {
				return err
			}
			if !os.SameFile(actual, dirInfo) {
				return nil
			}
			if reserved {
				return utils.RestoreDirectoryModTime(dir, ".", dirInfo.ModTime())
			}
			if err := dir.Remove(marker); err != nil {
				return err
			}
			if l.preserve[name] {
				return utils.RestoreDirectoryModTime(dir, ".", dirInfo.ModTime())
			}
			entryFile, err := dir.Open(".")
			if err != nil {
				return err
			}
			entries, readErr := entryFile.ReadDir(-1)
			readErr = errors.Join(readErr, entryFile.Close())
			if readErr != nil {
				return readErr
			}
			if len(entries) != 0 {
				return utils.RestoreDirectoryModTime(dir, ".", dirInfo.ModTime())
			}
			if err := dir.Close(); err != nil {
				dirOpen = false
				return err
			}
			dirOpen = false
			current, err := parentDir.Lstat(child)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !os.SameFile(actual, current) {
				return nil
			}
			return parentDir.Remove(child)
		}()
		result = errors.Join(result, cleanupErr)
	}
	return result
}
func (l *destinationLease) Close() error {
	if l == nil || l.root == nil {
		return nil
	}
	var result error
	for _, lease := range l.directories {
		dir, err := l.root.OpenRoot(lease.parent)
		if err != nil {
			result = errors.Join(result, err, lease.file.Close())
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		release, err := lockReservationDirectory(ctx, dir)
		cancel()
		if err != nil {
			result = errors.Join(result, err, lease.file.Close(), dir.Close())
			continue
		}
		info, statErr := dir.Stat(".")
		result = errors.Join(result, statErr, lease.release(dir))
		if statErr == nil {
			result = errors.Join(result, utils.RestoreDirectoryModTime(dir, ".", info.ModTime()))
		}
		result = errors.Join(result, release(), dir.Close())
	}
	result = errors.Join(result, l.rollbackCreatedDirectories())
	result = errors.Join(result, l.root.Close())
	l.root = nil
	l.directories = nil
	l.created = nil
	l.preserve = nil
	l.reservedParents = nil
	l.committed = false
	return result
}

func (c *Client) reserveDestinations(files, folders []string) error {
	var err error
	if state := c.Options.ResumeState; state != nil {
		state.mu.Lock()
		state.destinations.caseProbe = c.caseProbe
		err = state.destinations.reserve(c.stop.ctx, files, folders)
		state.mu.Unlock()
	} else {
		c.destinations.caseProbe = c.caseProbe
		err = c.destinations.reserve(c.stop.ctx, files, folders)
	}
	if err != nil {
		if ctxErr := c.ctxErr(); ctxErr != nil {
			return ctxErr
		}
		return &FileOperationError{Operation: "reserve destination", Path: ".", Err: err}
	}
	return nil
}
