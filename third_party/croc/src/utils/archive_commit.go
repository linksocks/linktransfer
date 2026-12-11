package utils

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	log "github.com/linksocks/linktransfer/third_party/croc/src/log"
)

type archiveBackup struct {
	dir           string
	dirInfo       os.FileInfo
	displaced     string
	displacedInfo os.FileInfo
	hash          []byte
	symlinkTarget string
}

type archiveCommitRecord struct {
	entryPath         string
	installed         os.FileInfo
	installedHash     []byte
	installedComplete bool
	backup            *archiveBackup
	displaced         bool
}

type archiveDirectorySnapshot struct {
	info    os.FileInfo
	modTime time.Time
	entries map[string]os.FileInfo
	stable  bool
}

func snapshotArchiveDirectory(root *os.Root, path string) (archiveDirectorySnapshot, error) {
	dir, err := root.Open(path)
	if err != nil {
		return archiveDirectorySnapshot{}, err
	}
	info, err := dir.Stat()
	if err != nil {
		return archiveDirectorySnapshot{}, errors.Join(err, dir.Close())
	}
	if !info.IsDir() {
		return archiveDirectorySnapshot{}, errors.Join(fmt.Errorf("output path is not a directory: %s", path), dir.Close())
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return archiveDirectorySnapshot{}, errors.Join(err, dir.Close())
	}
	snapshot := archiveDirectorySnapshot{
		info:    info,
		modTime: info.ModTime(),
		entries: make(map[string]os.FileInfo, len(entries)),
		stable:  true,
	}
	for _, entry := range entries {
		childInfo, err := root.Lstat(filepath.Join(path, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			snapshot.stable = false
			continue
		}
		if err != nil {
			return archiveDirectorySnapshot{}, errors.Join(err, dir.Close())
		}
		snapshot.entries[entry.Name()] = childInfo
	}
	currentInfo, statErr := dir.Stat()
	closeErr := dir.Close()
	if err := errors.Join(statErr, closeErr); err != nil {
		return archiveDirectorySnapshot{}, err
	}
	if !os.SameFile(info, currentInfo) || !info.ModTime().Equal(currentInfo.ModTime()) || len(snapshot.entries) != len(entries) {
		snapshot.stable = false
	}
	return snapshot, nil
}

func archiveDirectoryMatchesSnapshot(root *os.Root, path string, snapshot archiveDirectorySnapshot) (bool, error) {
	if !snapshot.stable {
		return false, nil
	}
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() || !os.SameFile(snapshot.info, info) {
		return false, nil
	}
	dir, err := root.Open(path)
	if err != nil {
		return false, err
	}
	entries, readErr := dir.ReadDir(-1)
	closeErr := dir.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return false, err
	}
	if len(entries) != len(snapshot.entries) {
		return false, nil
	}
	for _, entry := range entries {
		expected, ok := snapshot.entries[entry.Name()]
		if !ok {
			return false, nil
		}
		actual, err := root.Lstat(filepath.Join(path, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !os.SameFile(expected, actual) {
			return false, nil
		}
	}
	return true, nil
}

type archiveCreatedDirectory struct {
	path string
	info os.FileInfo
}

func mkdirAllArchiveTracked(root *os.Root, path string, created *[]archiveCreatedDirectory, originalSnapshots map[string]archiveDirectorySnapshot) error {
	path = filepath.Clean(path)
	if path == "." {
		if _, ok := originalSnapshots[path]; !ok {
			snapshot, err := snapshotArchiveDirectory(root, path)
			if err != nil {
				return err
			}
			originalSnapshots[path] = snapshot
		}
		return nil
	}
	info, err := root.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("output directory is not a real directory: %s", path)
		}
		if _, ok := originalSnapshots[path]; !ok {
			snapshot, err := snapshotArchiveDirectory(root, path)
			if err != nil {
				return err
			}
			originalSnapshots[path] = snapshot
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(path)
	if err := mkdirAllArchiveTracked(root, parent, created, originalSnapshots); err != nil {
		return err
	}
	if err := root.Mkdir(path, os.ModePerm); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		info, statErr := root.Lstat(path)
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("output directory changed during extraction: %s", path)
		}
		if _, ok := originalSnapshots[path]; !ok {
			snapshot, err := snapshotArchiveDirectory(root, path)
			if err != nil {
				return err
			}
			originalSnapshots[path] = snapshot
		}
		return nil
	}
	createdInfo, err := root.Lstat(path)
	if err != nil || !createdInfo.IsDir() || createdInfo.Mode()&os.ModeSymlink != 0 {
		return errors.Join(fmt.Errorf("created output directory changed during extraction: %s", path), err)
	}
	*created = append(*created, archiveCreatedDirectory{path: path, info: createdInfo})
	return nil
}

func rollbackArchiveDirectories(root *os.Root, created []archiveCreatedDirectory, originalSnapshots map[string]archiveDirectorySnapshot) error {
	var rollbackErrors []error
	for i := len(created) - 1; i >= 0; i-- {
		createdDir := created[i]
		current, err := root.Lstat(createdDir.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("inspect created directory %s during rollback: %w", createdDir.path, err))
			continue
		}
		if !current.IsDir() || !os.SameFile(createdDir.info, current) {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("created directory changed during rollback; preserved %s", createdDir.path))
			continue
		}
		if err := root.Remove(createdDir.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("remove created directory %s: %w", createdDir.path, err))
		}
	}
	for path, snapshot := range originalSnapshots {
		unchanged, err := archiveDirectoryMatchesSnapshot(root, path, snapshot)
		if err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("inspect directory %s after rollback: %w", path, err))
			continue
		}
		if !unchanged {
			continue
		}
		if err := RestoreDirectoryModTime(root, path, snapshot.modTime); err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("restore directory time for %s: %w", path, err))
		}
	}
	return errors.Join(rollbackErrors...)
}
func createArchiveBackup(ctx context.Context, root *os.Root, entryPath string, expected os.FileInfo, expectedHash []byte) (*archiveBackup, error) {
	if expected == nil {
		return nil, nil
	}
	if err := CheckDestinationSnapshot(root, entryPath, expected); err != nil {
		return nil, err
	}
	parent := filepath.Dir(entryPath)
	var backupDir string
	for attempt := 0; attempt < 8; attempt++ {
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return nil, err
		}
		backupDir = filepath.Join(parent, ".lt-extract-backup-"+hex.EncodeToString(token[:]))
		if err := root.Mkdir(backupDir, 0700); err == nil {
			break
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		backupDir = ""
	}
	if backupDir == "" {
		return nil, fmt.Errorf("could not allocate archive rollback directory for %s", entryPath)
	}
	dirInfo, err := root.Lstat(backupDir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return nil, errors.Join(fmt.Errorf("archive rollback directory changed during creation: %s", backupDir), err)
	}
	backup := &archiveBackup{
		dir:       backupDir,
		dirInfo:   dirInfo,
		displaced: filepath.Join(backupDir, "original"),
	}
	fail := func(err error) (*archiveBackup, error) {
		return nil, errors.Join(err, cleanupArchiveBackup(root, backup))
	}

	if expected.Mode()&os.ModeSymlink != 0 {
		target, err := root.Readlink(entryPath)
		if err != nil {
			return fail(err)
		}
		backup.symlinkTarget = target
		return backup, nil
	}
	if !expected.Mode().IsRegular() {
		return fail(fmt.Errorf("unsupported existing destination type: %s", entryPath))
	}

	originalHash, err := HashRootFile(ctx, root, entryPath, expected)
	if err != nil {
		if !errors.Is(err, os.ErrPermission) {
			return fail(err)
		}
		return backup, nil
	}
	if len(expectedHash) > 0 && !bytes.Equal(originalHash, expectedHash) {
		return fail(fmt.Errorf("destination content changed after overwrite approval: %q", entryPath))
	}
	backup.hash = originalHash
	return backup, nil
}
func verifyDisplacedArchiveFile(ctx context.Context, root *os.Root, entryPath string, expected os.FileInfo, backup *archiveBackup) error {
	if err := CheckDestinationSnapshot(root, backup.displaced, expected); err != nil {
		return err
	}
	if backup.symlinkTarget != "" {
		target, err := root.Readlink(backup.displaced)
		if err != nil {
			return err
		}
		if target != backup.symlinkTarget {
			return fmt.Errorf("destination symlink changed before archive commit: %s", entryPath)
		}
		return nil
	}
	if len(backup.hash) == 0 {
		return nil
	}
	actualHash, err := HashRootFile(ctx, root, backup.displaced, expected)
	if err != nil {
		return err
	}
	if !bytes.Equal(actualHash, backup.hash) {
		return fmt.Errorf("destination content changed before archive commit: %s", entryPath)
	}
	return nil
}

func copyArchiveFileContent(ctx context.Context, destination io.Writer, source io.Reader, expectedSize int64, contentHash io.Writer) (int64, error) {
	maxInt64 := int64(^uint64(0) >> 1)
	if expectedSize < 0 || expectedSize == maxInt64 {
		return 0, fmt.Errorf("invalid staged archive file size: %d", expectedSize)
	}
	written, err := io.Copy(io.MultiWriter(destination, contentHash), io.LimitReader(contextReader{ctx: ctx, Reader: source}, expectedSize+1))
	if err == nil && written != expectedSize {
		err = fmt.Errorf("staged archive file size changed during installation: expected %d bytes, copied %d", expectedSize, written)
	}
	return written, err
}

func installArchiveFileNoReplace(ctx context.Context, root *os.Root, temp, name string, expectedTemp os.FileInfo, expectedHash []byte) (os.FileInfo, bool, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, nil, err
	}
	if expectedTemp == nil || !expectedTemp.Mode().IsRegular() || expectedTemp.Size() < 0 || expectedTemp.Size() == int64(^uint64(0)>>1) || len(expectedHash) == 0 {
		return nil, false, nil, fmt.Errorf("staged archive file identity is unavailable: %s", temp)
	}
	if err := CheckDestinationSnapshot(root, temp, expectedTemp); err != nil {
		return nil, false, nil, fmt.Errorf("staged archive file changed before installation: %s: %w", temp, err)
	}
	if err := CheckDestinationSnapshot(root, name, nil); err != nil {
		return nil, false, nil, err
	}
	tempInfo, err := root.Lstat(temp)
	if err != nil {
		return nil, false, nil, err
	}
	if !SameFileSnapshot(expectedTemp, tempInfo) {
		return nil, false, nil, fmt.Errorf("staged archive file changed before installation: %s", temp)
	}
	if err := root.Link(temp, name); err == nil {
		installed, statErr := root.Lstat(name)
		if statErr != nil {
			return tempInfo, true, nil, statErr
		}
		if !SameFileSnapshot(expectedTemp, installed) {
			return installed, true, nil, fmt.Errorf("staged archive file changed during installation: %s", temp)
		}
		return installed, true, nil, nil
	} else if errors.Is(err, os.ErrExist) {
		return nil, false, nil, err
	}

	source, err := root.Open(temp)
	if err != nil {
		return nil, false, nil, err
	}
	sourceInfo, err := source.Stat()
	if err != nil || !SameFileSnapshot(expectedTemp, sourceInfo) {
		return nil, false, nil, errors.Join(fmt.Errorf("staged archive file changed while opening: %s", temp), err, source.Close())
	}
	destination, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, sourceInfo.Mode().Perm())
	if err != nil {
		return nil, false, nil, errors.Join(err, source.Close())
	}
	created, statErr := destination.Stat()
	contentHash := sha256.New()
	_, copyErr := copyArchiveFileContent(ctx, destination, source, expectedTemp.Size(), contentHash)
	if copyErr == nil {
		copyErr = ctx.Err()
	}
	if copyErr == nil && !bytes.Equal(contentHash.Sum(nil), expectedHash) {
		copyErr = fmt.Errorf("staged archive file content changed during installation: %s", temp)
	}
	if copyErr == nil {
		copyErr = destination.Chmod(sourceInfo.Mode().Perm())
	}
	if copyErr == nil {
		copyErr = destination.Sync()
	}
	sourceAfter, sourceStatErr := source.Stat()
	tempAfter, tempStatErr := root.Lstat(temp)
	if copyErr == nil && (sourceStatErr != nil || tempStatErr != nil || !SameFileSnapshot(expectedTemp, sourceAfter) || !SameFileSnapshot(expectedTemp, tempAfter)) {
		copyErr = errors.Join(fmt.Errorf("staged archive file changed during installation: %s", temp), sourceStatErr, tempStatErr)
	}
	closeErr := destination.Close()
	sourceCloseErr := source.Close()
	partialHash := contentHash.Sum(nil)
	if err := errors.Join(statErr, copyErr, closeErr, sourceCloseErr); err != nil {
		if current, statErr := root.Lstat(name); statErr == nil && created != nil && os.SameFile(created, current) {
			return current, false, partialHash, err
		}
		return nil, false, partialHash, err
	}
	if err := root.Chtimes(name, sourceInfo.ModTime(), sourceInfo.ModTime()); err != nil {
		if current, statErr := root.Lstat(name); statErr == nil && created != nil && os.SameFile(created, current) {
			return current, false, partialHash, err
		}
		return nil, false, partialHash, err
	}
	installed, err := root.Lstat(name)
	if err != nil {
		return created, true, partialHash, err
	}
	if created != nil && !os.SameFile(created, installed) {
		return nil, false, partialHash, fmt.Errorf("destination changed during archive installation: %s", name)
	}
	return installed, true, partialHash, nil
}
func cleanupArchiveBackup(root *os.Root, backup *archiveBackup) error {
	if backup == nil {
		return nil
	}
	var cleanupErrors []error
	if backup.displaced != "" {
		current, err := root.Lstat(backup.displaced)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanupErrors = append(cleanupErrors, err)
		} else if err == nil {
			if backup.displacedInfo == nil || !os.SameFile(backup.displacedInfo, current) {
				cleanupErrors = append(cleanupErrors, fmt.Errorf("archive rollback file changed; preserved %s", backup.displaced))
				return errors.Join(cleanupErrors...)
			}
			if backup.symlinkTarget != "" {
				target, readErr := root.Readlink(backup.displaced)
				if readErr != nil || target != backup.symlinkTarget {
					cleanupErrors = append(cleanupErrors, errors.Join(fmt.Errorf("archive rollback symlink changed; preserved %s", backup.displaced), readErr))
					return errors.Join(cleanupErrors...)
				}
			} else {
				if len(backup.hash) == 0 {
					cleanupErrors = append(cleanupErrors, fmt.Errorf("archive rollback file content identity is unavailable; preserved %s", backup.displaced))
					return errors.Join(cleanupErrors...)
				}
				actualHash, hashErr := HashRootFile(context.Background(), root, backup.displaced, backup.displacedInfo)
				if hashErr != nil || !bytes.Equal(actualHash, backup.hash) {
					cleanupErrors = append(cleanupErrors, errors.Join(fmt.Errorf("archive rollback file content changed; preserved %s", backup.displaced), hashErr))
					return errors.Join(cleanupErrors...)
				}
			}
			if err := root.Remove(backup.displaced); err != nil && !errors.Is(err, os.ErrNotExist) {
				cleanupErrors = append(cleanupErrors, err)
				return errors.Join(cleanupErrors...)
			}
		}
	}
	if backup.dir != "" {
		current, err := root.Lstat(backup.dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanupErrors = append(cleanupErrors, err)
		} else if err == nil {
			if backup.dirInfo == nil || !os.SameFile(backup.dirInfo, current) {
				cleanupErrors = append(cleanupErrors, fmt.Errorf("archive rollback directory changed; preserved %s", backup.dir))
				return errors.Join(cleanupErrors...)
			}
			if err := root.Remove(backup.dir); err != nil && !errors.Is(err, os.ErrNotExist) {
				cleanupErrors = append(cleanupErrors, err)
			}
		}
	}
	return errors.Join(cleanupErrors...)
}

func rollbackArchiveCommit(root *os.Root, records []archiveCommitRecord) error {
	var rollbackErrors []error
	for i := len(records) - 1; i >= 0; i-- {
		record := records[i]
		if record.installed != nil {
			current, err := root.Lstat(record.entryPath)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("inspect %s during rollback: %w", record.entryPath, err))
				continue
			}
			if err == nil {
				if !os.SameFile(record.installed, current) || record.installed.Size() != current.Size() || record.installed.Mode() != current.Mode() {
					rollbackErrors = append(rollbackErrors, fmt.Errorf("destination changed during rollback; preserved rollback copy at %s", backupRecoveryPath(record.backup)))
					continue
				}
				if len(record.installedHash) == 0 {
					rollbackErrors = append(rollbackErrors, fmt.Errorf("cannot verify installed file during rollback; preserved it at %s", record.entryPath))
					continue
				}
				actualHash, hashErr := HashRootFile(context.Background(), root, record.entryPath, nil)
				latest, statErr := root.Lstat(record.entryPath)
				if hashErr != nil || statErr != nil || !os.SameFile(record.installed, latest) || !SameFileSnapshot(current, latest) {
					verificationErr := errors.Join(hashErr, statErr)
					if verificationErr == nil {
						verificationErr = fmt.Errorf("destination changed during rollback verification")
					}
					rollbackErrors = append(rollbackErrors, fmt.Errorf("verify %s during rollback; preserved it: %w", record.entryPath, verificationErr))
					continue
				}
				if !bytes.Equal(actualHash, record.installedHash) {
					rollbackErrors = append(rollbackErrors, fmt.Errorf("destination content changed during rollback; preserved rollback copy at %s", backupRecoveryPath(record.backup)))
					continue
				}
				if err := root.Remove(record.entryPath); err != nil {
					rollbackErrors = append(rollbackErrors, fmt.Errorf("remove %s during rollback: %w", record.entryPath, err))
					continue
				}
			}
		}
		if record.backup == nil {
			continue
		}
		if !record.displaced {
			if err := cleanupArchiveBackup(root, record.backup); err != nil {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("clean rollback copy for %s: %w", record.entryPath, err))
			}
			continue
		}
		if exists, err := archivePathExists(root, record.entryPath); err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("inspect %s before restore: %w", record.entryPath, err))
			continue
		} else if exists {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("cannot restore %s because the destination changed; recover the original from %s", record.entryPath, backupRecoveryPath(record.backup)))
			continue
		}
		restorePath := record.backup.displaced
		if record.backup.displacedInfo == nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("cannot verify rollback copy for %s; preserved %s", record.entryPath, restorePath))
			continue
		}
		if err := verifyDisplacedArchiveFile(context.Background(), root, record.entryPath, record.backup.displacedInfo, record.backup); err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("rollback copy changed for %s; preserved %s: %w", record.entryPath, restorePath, err))
			continue
		}
		if err := root.Rename(restorePath, record.entryPath); err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("restore %s from %s: %w", record.entryPath, restorePath, err))
			continue
		}
		if err := cleanupArchiveBackup(root, record.backup); err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("clean rollback copy for %s: %w", record.entryPath, err))
		}
	}
	return errors.Join(rollbackErrors...)
}

func archivePathExists(root *os.Root, path string) (bool, error) {
	_, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func backupRecoveryPath(backup *archiveBackup) string {
	if backup == nil {
		return "<no backup>"
	}
	return backup.displaced
}

func commitStagedArchiveFiles(ctx context.Context, root *os.Root, stagedFiles []stagedArchiveFile, modTimes map[string]time.Time, preservePermissions bool, manifestSinks []map[string][]byte, destination string) error {
	records := make([]archiveCommitRecord, 0, len(stagedFiles))
	fail := func(err error) error {
		return errors.Join(err, rollbackArchiveCommit(root, records))
	}
	for _, staged := range stagedFiles {
		if staged.temp == nil || staged.temp.info == nil || len(staged.hash) == 0 {
			return fmt.Errorf("staged archive file identity is unavailable: %s", staged.entryPath)
		}
		current, err := root.Lstat(staged.temp.path)
		if err != nil {
			return fmt.Errorf("inspect staged archive file %s: %w", staged.entryPath, err)
		}
		if !os.SameFile(staged.temp.info, current) {
			return fmt.Errorf("staged archive file was replaced; preserved %s", staged.temp.path)
		}
		staged.temp.info = current
		actualHash, err := HashRootFile(ctx, root, staged.temp.path, current)
		if err != nil {
			return fmt.Errorf("verify staged archive file %s: %w", staged.entryPath, err)
		}
		if bytes.Equal(actualHash, staged.hash) {
			continue
		}
		if staged.existing != nil {
			return fmt.Errorf("staged archive file content changed; preserved %s", staged.temp.path)
		}
		installed, _, installedHash, installErr := installArchiveFileNoReplace(ctx, root, staged.temp.path, staged.entryPath, current, actualHash)
		if installErr != nil {
			if installed == nil || len(installedHash) == 0 {
				return errors.Join(fmt.Errorf("staged archive file content changed; preserved %s", staged.temp.path), installErr)
			}
			cleanupErr := removeIncompleteArchiveFile(root, staged.entryPath, installed, installedHash)
			return errors.Join(fmt.Errorf("staged archive file content changed; preserved %s", staged.temp.path), installErr, cleanupErr)
		}
		if installed == nil {
			return fmt.Errorf("staged archive file content changed; preserved %s: no destination file was installed", staged.temp.path)
		}
		if len(installedHash) == 0 {
			installedHash, installErr = HashRootFile(context.Background(), root, staged.entryPath, installed)
		}
		if installErr != nil || !bytes.Equal(installedHash, actualHash) {
			return errors.Join(fmt.Errorf("staged archive file content changed; preserved staged file %s and destination %s", staged.temp.path, staged.entryPath), installErr)
		}
		cleanupErr := removeIncompleteArchiveFile(root, staged.temp.path, current, actualHash)
		return errors.Join(fmt.Errorf("staged archive file content changed; preserved %s", staged.entryPath), cleanupErr)
	}
	for _, staged := range stagedFiles {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		records = append(records, archiveCommitRecord{entryPath: staged.entryPath})
		recordIndex := len(records) - 1
		if staged.existing != nil {
			backup, err := createArchiveBackup(ctx, root, staged.entryPath, staged.existing, staged.existingHash)
			if err != nil {
				return fail(fmt.Errorf("backup existing file %s: %w", staged.entryPath, err))
			}
			records[recordIndex].backup = backup
			if err := CheckDestinationSnapshot(root, staged.entryPath, staged.existing); err != nil {
				return fail(fmt.Errorf("inspect destination before replacement %s: %w", staged.entryPath, err))
			}
			if err := root.Rename(staged.entryPath, backup.displaced); err != nil {
				return fail(fmt.Errorf("move existing destination into rollback storage %s: %w", staged.entryPath, err))
			}
			backup.displacedInfo = staged.existing
			records[recordIndex].displaced = true
			currentDisplaced, statErr := root.Lstat(backup.displaced)
			if statErr != nil || !os.SameFile(staged.existing, currentDisplaced) {
				return fail(errors.Join(fmt.Errorf("destination changed while moving original into rollback storage: %s", staged.entryPath), statErr))
			}
			backup.displacedInfo = currentDisplaced
			if err := verifyDisplacedArchiveFile(ctx, root, staged.entryPath, staged.existing, backup); err != nil {
				return fail(fmt.Errorf("destination changed before replacement %s: %w", staged.entryPath, err))
			}
		}
		installed, complete, partialHash, err := installArchiveFileNoReplace(ctx, root, staged.temp.path, staged.entryPath, staged.temp.info, staged.hash)
		if installed != nil {
			records[recordIndex].installed = installed
			records[recordIndex].installedComplete = complete
			if complete {
				records[recordIndex].installedHash = append([]byte(nil), staged.hash...)
			} else {
				if len(partialHash) == 0 {
					return fail(fmt.Errorf("install archive file %s: partial content identity is unavailable", staged.entryPath))
				}
				records[recordIndex].installedHash = append([]byte(nil), partialHash...)
			}
		}
		if err != nil {
			return fail(fmt.Errorf("install archive file %s: %w", staged.entryPath, err))
		}
		if installed == nil {
			return fail(fmt.Errorf("inspect installed archive file %s: no file information returned", staged.entryPath))
		}
	}
	for entryPath, modTime := range modTimes {
		if err := root.Chtimes(entryPath, modTime, modTime); err != nil && !errors.Is(err, os.ErrPermission) {
			return fail(fmt.Errorf("set modification time for %s: %w", entryPath, err))
		}
	}
	for i := range records {
		record := &records[i]
		if record.installed == nil {
			continue
		}
		current, err := root.Lstat(record.entryPath)
		if err != nil || !os.SameFile(record.installed, current) || record.installed.Size() != current.Size() || record.installed.Mode() != current.Mode() {
			return fail(errors.Join(fmt.Errorf("verify extracted archive entry %s: destination changed", record.entryPath), err))
		}
		actualHash, err := HashRootFile(ctx, root, record.entryPath, current)
		if err != nil {
			return fail(fmt.Errorf("verify extracted archive entry %s: %w", record.entryPath, err))
		}
		if !bytes.Equal(actualHash, record.installedHash) {
			return fail(fmt.Errorf("verify extracted archive entry %s: file content changed", record.entryPath))
		}
		record.installed = current
		if os.SameFile(stagedFiles[i].temp.info, current) {
			stagedFiles[i].temp.info = current
		}
	}
	for _, staged := range stagedFiles {
		current, err := root.Lstat(staged.temp.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fail(fmt.Errorf("inspect staged archive file before cleanup %s: %w", staged.temp.path, err))
		}
		if !os.SameFile(staged.temp.info, current) {
			return fail(fmt.Errorf("staged archive file changed before cleanup; preserved %s", staged.temp.path))
		}
		staged.temp.info = current
		if err := removeIncompleteArchiveFile(root, staged.temp.path, staged.temp.info, staged.hash); err != nil {
			return fail(fmt.Errorf("remove staged archive file %s: %w", staged.temp.path, err))
		}
	}
	if preservePermissions {
		for i, staged := range stagedFiles {
			if err := chmodRootFile(root, staged.entryPath, records[i].installed, staged.mode); err != nil {
				return fail(fmt.Errorf("set permissions for %s: %w", staged.entryPath, err))
			}
			updated, err := root.Lstat(staged.entryPath)
			if err != nil {
				return fail(fmt.Errorf("inspect permissions for %s: %w", staged.entryPath, err))
			}
			records[i].installed = updated
		}
	}
	for _, record := range records {
		if err := cleanupArchiveBackup(root, record.backup); err != nil {
			log.Warnf("could not remove archive rollback storage for %s: %v", record.entryPath, err)
		}
	}
	for entryPath, modTime := range modTimes {
		if err := root.Chtimes(entryPath, modTime, modTime); err != nil && !errors.Is(err, os.ErrPermission) {
			log.Warnf("could not restore directory modification time for %s: %v", entryPath, err)
		}
	}
	if len(manifestSinks) > 0 && manifestSinks[0] != nil {
		for i, staged := range stagedFiles {
			if preservePermissions && staged.mode.Perm()&0o400 == 0 {
				continue
			}
			manifestSinks[0][filepath.Join(destination, staged.entryPath)] = append([]byte(nil), records[i].installedHash...)
		}
	}
	return nil
}
