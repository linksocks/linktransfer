package croc

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/message"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

// ResumeState retains receive state across attempts in one receive command.
type ResumeState struct {
	mu            sync.Mutex
	files         map[string]resumeRecord
	archiveDir    string
	archiveInfo   os.FileInfo
	stdoutStarted bool
	destinations  destinationLease
}

// StdoutStarted reports whether a receive attempt may have written irrevocable output.
func (s *ResumeState) StdoutStarted() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stdoutStarted
}

func (s *ResumeState) markStdoutStarted() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stdoutStarted = true
}

type resumeRecord struct {
	source string
	target os.FileInfo
}

func newArchiveStagingDir() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return os.MkdirTemp(cwd, ".lt-archive-")
}

func removeOwnedTempDirectory(path string, expected os.FileInfo) (retErr error) {
	if path == "" {
		return nil
	}
	if expected == nil || !expected.IsDir() || expected.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("temporary directory ownership cannot be verified; preserved %s", path)
	}
	parentRoot, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() {
		retErr = errors.Join(retErr, parentRoot.Close())
	}()
	name := filepath.Base(path)
	current, err := parentRoot.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !current.IsDir() || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(expected, current) {
		return fmt.Errorf("temporary directory changed; preserved %s", path)
	}
	var quarantine string
	for attempt := 0; attempt < 8; attempt++ {
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return err
		}
		candidate := ".lt-cleanup-" + hex.EncodeToString(token[:])
		if _, err := parentRoot.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			quarantine = candidate
			break
		} else if err != nil {
			return err
		}
	}
	if quarantine == "" {
		return fmt.Errorf("could not allocate temporary cleanup path for %s", path)
	}
	if err := parentRoot.Rename(name, quarantine); err != nil {
		return err
	}
	moved, err := parentRoot.Lstat(quarantine)
	if err != nil || !os.SameFile(expected, moved) {
		restoreErr := error(nil)
		if _, statErr := parentRoot.Lstat(name); errors.Is(statErr, os.ErrNotExist) {
			restoreErr = parentRoot.Rename(quarantine, name)
		}
		return errors.Join(fmt.Errorf("temporary directory changed during cleanup; preserved %s", filepath.Join(filepath.Dir(path), quarantine)), err, restoreErr)
	}
	if err := parentRoot.RemoveAll(quarantine); err != nil {
		restoreErr := error(nil)
		if _, statErr := parentRoot.Lstat(name); errors.Is(statErr, os.ErrNotExist) {
			restoreErr = parentRoot.Rename(quarantine, name)
		}
		return errors.Join(fmt.Errorf("remove temporary directory %s: %w", path, err), restoreErr)
	}
	return nil
}

func (s *ResumeState) archiveStagingDir() (string, error) {
	if s == nil {
		return newArchiveStagingDir()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.archiveDir == "" {
		dir, err := newArchiveStagingDir()
		if err != nil {
			return "", err
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", errors.Join(fmt.Errorf("inspect archive staging directory: %s", dir), err)
		}
		s.archiveDir = dir
		s.archiveInfo = info
	} else if s.archiveInfo == nil {
		return "", fmt.Errorf("archive staging directory ownership is unavailable: %s", s.archiveDir)
	}
	return s.archiveDir, nil
}

func (s *ResumeState) commitDestinations() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.destinations.commit()
}

func (c *Client) commitDestinations() {
	if state := c.Options.ResumeState; state != nil {
		state.commitDestinations()
		return
	}
	c.destinations.commit()
}

// Close removes private archive payloads retained across connection attempts.
func (s *ResumeState) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.archiveDir != "" {
		err = removeOwnedTempDirectory(s.archiveDir, s.archiveInfo)
		if err == nil {
			s.archiveDir = ""
			s.archiveInfo = nil
		}
	}
	return errors.Join(err, s.destinations.Close())
}
func (c *Client) prepareArchiveStaging() error {
	var dir string
	for i := range c.FilesToTransfer {
		file := &c.FilesToTransfer[i]
		if !file.TempFile {
			continue
		}
		if dir == "" {
			var err error
			if c.Options.ResumeState != nil {
				dir, err = c.Options.ResumeState.archiveStagingDir()
			} else {
				dir, err = newArchiveStagingDir()
				if err == nil {
					c.archiveDirInfo, err = os.Lstat(dir)
					if err == nil && (!c.archiveDirInfo.IsDir() || c.archiveDirInfo.Mode()&os.ModeSymlink != 0) {
						err = fmt.Errorf("archive staging path is not a real directory: %s", dir)
					}
				}
				if err == nil {
					c.archiveDir = dir
				}
			}
			if err != nil {
				return &FileOperationError{Operation: "create archive staging directory", Path: ".", Err: err}
			}
		}
		identity := filepath.ToSlash(filepath.Join(file.FolderRemote, file.Name)) + "\x00" + resumeIdentity(*file)
		key := sha256.Sum256([]byte(identity))
		file.FolderRemote = filepath.Join(filepath.Base(dir), hex.EncodeToString(key[:]))
	}
	return nil
}

func (c *Client) validateReceiveDestinations() error {
	for _, file := range c.FilesToTransfer {
		if file.TempFile && !c.Options.SendingText && file.Size > c.Options.MaxArchiveBytes {
			return &FileOperationError{Operation: "validate archive size", Path: file.Name, Err: fmt.Errorf("archive exceeds configured compressed size limit: %d bytes, limit is %d bytes", file.Size, c.Options.MaxArchiveBytes)}
		}
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()
	files := make([]string, 0, len(c.FilesToTransfer))
	folders := make([]string, 0, len(c.EmptyFoldersToTransfer))
	for i, file := range c.FilesToTransfer {
		if !file.TempFile && !c.fileFinished(i) {
			files = append(files, filepath.Join(file.FolderRemote, file.Name))
		}
	}
	for _, folder := range c.EmptyFoldersToTransfer {
		folders = append(folders, folder.FolderRemote)
	}
	if err := utils.ValidateDestinationPaths(c.stop.ctx, root, files, folders, true); err != nil {
		if ctxErr := c.ctxErr(); ctxErr != nil {
			return ctxErr
		}
		return destinationInspectionError(err, ".")
	}
	return c.reserveDestinations(files, folders)
}

func (c *Client) validateReceiveFile(root *os.Root, filename string) error {
	if err := utils.ValidateDestinationPaths(c.stop.ctx, root, []string{filename}, nil, true); err != nil {
		if ctxErr := c.ctxErr(); ctxErr != nil {
			return ctxErr
		}
		return destinationInspectionError(err, filename)
	}
	return nil
}

func (c *Client) verifyApprovedDestination(root *os.Root, filename string, expected os.FileInfo, expectedHash []byte) error {
	if expected == nil || len(expectedHash) == 0 {
		return nil
	}
	var actualHash []byte
	if err := c.withReceiverHeartbeat(func() error {
		var err error
		actualHash, err = c.stop.hashRootFile(root, filename, c.Options.HashAlgorithm)
		return err
	}); err != nil {
		return &FileOperationError{Operation: "verify destination before overwrite", Path: filename, Err: err}
	}
	if !bytes.Equal(actualHash, expectedHash) {
		return &FileOperationError{Operation: "inspect destination", Path: filename, Err: fmt.Errorf("destination content changed after overwrite approval")}
	}
	if err := utils.CheckDestinationSnapshot(root, filename, expected); err != nil {
		return &FileOperationError{Operation: "inspect destination", Path: filename, Err: err}
	}
	return nil
}

func destinationInspectionError(err error, path string) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return &FileOperationError{Operation: pathErr.Op, Path: pathErr.Path, Err: pathErr.Err}
	}
	return &FileOperationError{Operation: "inspect output path", Path: path, Err: err}
}

func resumeIdentity(f FileInfo) string {
	return fmt.Sprintf("%d:%s", f.Size, hex.EncodeToString(f.Hash))
}

func (s *ResumeState) started(f FileInfo, info os.FileInfo) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files == nil {
		s.files = make(map[string]resumeRecord)
	}
	s.files[filepath.Join(f.FolderRemote, f.Name)] = resumeRecord{source: resumeIdentity(f), target: info}
}
func (s *ResumeState) refresh(f FileInfo, info os.FileInfo) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := filepath.Join(f.FolderRemote, f.Name)
	record, ok := s.files[key]
	if ok && record.source == resumeIdentity(f) && record.target != nil && info != nil && os.SameFile(record.target, info) {
		record.target = info
		s.files[key] = record
	}
}

func (s *ResumeState) finished(f FileInfo) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.files, filepath.Join(f.FolderRemote, f.Name))
}
func (s *ResumeState) allows(f FileInfo, target os.FileInfo) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.files[filepath.Join(f.FolderRemote, f.Name)]
	return ok && record.source == resumeIdentity(f) && target != nil && utils.SameFileSnapshot(record.target, target)
}
func (c *Client) autoResumeAllowed(f FileInfo) bool {
	if !c.Options.AutoResume {
		return false
	}
	filename, err := c.receiveRelativePath(filepath.Join(f.FolderRemote, f.Name))
	if err != nil {
		return false
	}
	root, err := c.receiveRoot()
	if err != nil {
		return false
	}
	defer root.Close()
	info, err := root.Lstat(filename)
	return err == nil && c.Options.ResumeState.allows(f, info)
}

func (c *Client) fileFinished(index int) bool {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	_, finished := c.FilesHasFinished[index]
	_, skipped := c.conflictSkipped[index]
	return finished || skipped
}

func (c *Client) fileSkipped(index int) bool {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	_, skipped := c.conflictSkipped[index]
	return skipped
}

func (c *Client) markFileFinished(index int, expected os.FileInfo) error {
	file := c.FilesToTransfer[index]
	filename, err := c.receiveRelativePath(filepath.Join(file.FolderRemote, file.Name))
	if err != nil {
		return &FileOperationError{Operation: "inspect completed file", Path: c.receivePath(filename), Err: err}
	}
	root, err := c.receiveRoot()
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()
	info, err := root.Lstat(filename)
	if err != nil {
		return &FileOperationError{Operation: "inspect completed file", Path: c.receivePath(filename), Err: err}
	}
	if expected != nil && !utils.SameFileSnapshot(expected, info) {
		return &FileOperationError{Operation: "inspect completed file", Path: c.receivePath(filename), Err: fmt.Errorf("destination changed during transfer")}
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.finishedSnapshots == nil {
		c.finishedSnapshots = make(map[int]os.FileInfo)
	}
	c.finishedSnapshots[index] = info
	c.FilesHasFinished[index] = struct{}{}
	return nil
}

func (c *Client) validateFinishedFile(index int) error {
	file := c.FilesToTransfer[index]
	filename, err := c.receiveRelativePath(filepath.Join(file.FolderRemote, file.Name))
	if err != nil {
		return &FileOperationError{Operation: "inspect completed file", Path: c.receivePath(filename), Err: err}
	}
	c.mutex.Lock()
	expected := c.finishedSnapshots[index]
	c.mutex.Unlock()
	root, err := c.receiveRoot()
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()
	actual, err := root.Lstat(filename)
	if err != nil {
		return &FileOperationError{Operation: "inspect completed file", Path: c.receivePath(filename), Err: err}
	}
	if !utils.SameFileSnapshot(expected, actual) {
		return &FileOperationError{Operation: "inspect completed file", Path: c.receivePath(filename), Err: fmt.Errorf("destination changed during transfer")}
	}
	return nil
}

func (c *Client) receiveRoot() (*os.Root, error) {
	if c.stdoutDir != "" {
		return os.OpenRoot(c.stdoutDir)
	}
	return os.OpenRoot(".")
}

func (c *Client) receivePath(filename string) string {
	if c.stdoutDir != "" {
		return filepath.Join(c.stdoutDir, filename)
	}
	return filename
}

func (c *Client) receiveRelativePath(filename string) (string, error) {
	if !filepath.IsAbs(filename) {
		if !filepath.IsLocal(filename) {
			return "", fmt.Errorf("invalid receive path")
		}
		return filepath.Clean(filename), nil
	}
	if c.stdoutDir == "" {
		return "", fmt.Errorf("absolute path is outside the receive root")
	}
	relative, err := filepath.Rel(c.stdoutDir, filename)
	if err != nil || !filepath.IsLocal(relative) {
		return "", fmt.Errorf("absolute path is outside the receive root")
	}
	return relative, nil
}

func (c *Client) rememberPartialFile() {
	if c.CurrentFile == nil || c.FilesToTransferCurrentNum < 0 || c.FilesToTransferCurrentNum >= len(c.FilesToTransfer) {
		return
	}
	if info, err := c.CurrentFile.Stat(); err == nil {
		c.Options.ResumeState.refresh(c.FilesToTransfer[c.FilesToTransferCurrentNum], info)
	}
}

// Stdout transfers stage payloads in a private directory rather than using the
// sender's names in the user's output directory.
func (c *Client) prepareStdout() error {
	dir, err := os.MkdirTemp("", ".lt-stdout-")
	if err != nil {
		return &FileOperationError{Operation: "create stdout staging directory", Path: os.TempDir(), Err: err}
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return &FileOperationError{Operation: "inspect stdout staging directory", Path: dir, Err: errors.Join(err, fmt.Errorf("not a real directory"))}
	}
	c.stdoutDir = dir
	c.stdoutDirInfo = info
	for i := range c.FilesToTransfer {
		c.FilesToTransfer[i].FolderRemote = fmt.Sprint(i)
	}
	c.EmptyFoldersToTransfer = nil
	return nil
}

func (c *Client) cleanupReceiveFiles() error {
	c.mutex.Lock()
	var err error
	if c.CurrentFile != nil {
		c.rememberPartialFile()
		err = c.fileOps.closeFile(c.CurrentFile, c.CurrentFile.Name())
		c.CurrentFile = nil
		c.CurrentFileIsClosed = true
	}
	c.mutex.Unlock()
	if c.stdoutDir != "" {
		cleanupErr := removeOwnedTempDirectory(c.stdoutDir, c.stdoutDirInfo)
		err = errors.Join(err, cleanupErr)
		if cleanupErr == nil {
			c.stdoutDir = ""
			c.stdoutDirInfo = nil
		}
	}
	if c.archiveDir != "" {
		cleanupErr := removeOwnedTempDirectory(c.archiveDir, c.archiveDirInfo)
		err = errors.Join(err, cleanupErr)
		if cleanupErr == nil {
			c.archiveDir = ""
			c.archiveDirInfo = nil
		}
	}
	return errors.Join(err, c.destinations.Close())
}

func restoreReceivedTempFile(root *os.Root, quarantine, relative string, expected os.FileInfo, recoveryPath string, cause error) error {
	if err := root.Link(quarantine, relative); err != nil {
		return errors.Join(cause, fmt.Errorf("preserved temporary archive at %s", recoveryPath), err)
	}
	restored, err := root.Lstat(relative)
	if err != nil || expected == nil || !os.SameFile(expected, restored) || !utils.SameFileSnapshot(expected, restored) {
		return errors.Join(cause, fmt.Errorf("temporary archive restore could not be verified; recovery copy preserved at %s", recoveryPath), err)
	}
	return errors.Join(cause, fmt.Errorf("temporary archive restored; recovery copy retained at %s", recoveryPath))
}

func (c *Client) removeReceivedTempFile(index int) error {
	if index < 0 || index >= len(c.FilesToTransfer) {
		return &FileOperationError{Operation: "remove temporary archive", Path: ".", Err: fmt.Errorf("invalid file index %d", index)}
	}
	file := c.FilesToTransfer[index]
	filename := filepath.Join(file.FolderRemote, file.Name)
	relative, err := c.receiveRelativePath(filename)
	if err != nil {
		return &FileOperationError{Operation: "inspect temporary archive", Path: c.receivePath(filename), Err: err}
	}
	c.mutex.Lock()
	expected := c.finishedSnapshots[index]
	c.mutex.Unlock()
	if expected == nil {
		return &FileOperationError{Operation: "remove temporary archive", Path: c.receivePath(filename), Err: fmt.Errorf("archive identity is unavailable")}
	}
	root, err := c.receiveRoot()
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()
	actual, err := root.Lstat(relative)
	if err != nil {
		return &FileOperationError{Operation: "inspect temporary archive", Path: c.receivePath(filename), Err: err}
	}
	if !actual.Mode().IsRegular() || !os.SameFile(expected, actual) || !utils.SameFileSnapshot(expected, actual) {
		return &FileOperationError{Operation: "remove temporary archive", Path: c.receivePath(filename), Err: fmt.Errorf("archive changed after extraction; preserved")}
	}

	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return &FileOperationError{Operation: "prepare temporary archive cleanup", Path: c.receivePath(filename), Err: err}
	}
	quarantine := filepath.Join(filepath.Dir(relative), ".lt-cleanup-"+hex.EncodeToString(token[:]))
	placeholder, err := root.OpenFile(quarantine, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return &FileOperationError{Operation: "prepare temporary archive cleanup", Path: c.receivePath(filename), Err: err}
	}
	placeholderInfo, statErr := placeholder.Stat()
	closeErr := placeholder.Close()
	if err := errors.Join(statErr, closeErr); err != nil {
		if placeholderInfo != nil {
			if current, lstatErr := root.Lstat(quarantine); lstatErr == nil && os.SameFile(placeholderInfo, current) {
				err = errors.Join(err, root.Remove(quarantine))
			}
		}
		return &FileOperationError{Operation: "prepare temporary archive cleanup", Path: c.receivePath(filename), Err: err}
	}
	if err := root.Rename(relative, quarantine); err != nil {
		if current, lstatErr := root.Lstat(quarantine); lstatErr == nil && os.SameFile(placeholderInfo, current) {
			err = errors.Join(err, root.Remove(quarantine))
		}
		return &FileOperationError{Operation: "move temporary archive for cleanup", Path: c.receivePath(filename), Err: err}
	}

	restore := func(cause error) error {
		return restoreReceivedTempFile(root, quarantine, relative, expected, c.receivePath(quarantine), cause)
	}
	moved, err := root.Lstat(quarantine)
	if err != nil {
		return &FileOperationError{Operation: "inspect temporary archive during cleanup", Path: c.receivePath(filename), Err: restore(err)}
	}
	if !moved.Mode().IsRegular() || !os.SameFile(expected, moved) || !utils.SameFileSnapshot(expected, moved) {
		return &FileOperationError{Operation: "remove temporary archive", Path: c.receivePath(filename), Err: restore(fmt.Errorf("archive changed during cleanup; original preserved"))}
	}
	algorithm := c.Options.HashAlgorithm
	if algorithm == "" {
		algorithm = "xxhash"
	}
	actualHash, err := c.stop.hashRootFile(root, quarantine, algorithm)
	if err != nil || !bytes.Equal(actualHash, file.Hash) {
		if err == nil {
			err = fmt.Errorf("archive content changed during cleanup")
		}
		return &FileOperationError{Operation: "verify temporary archive during cleanup", Path: c.receivePath(filename), Err: restore(err)}
	}
	current, err := root.Lstat(quarantine)
	if err != nil || !os.SameFile(expected, current) {
		return &FileOperationError{Operation: "inspect temporary archive during cleanup", Path: c.receivePath(filename), Err: restore(errors.Join(fmt.Errorf("archive changed before cleanup"), err))}
	}
	if err := root.Remove(quarantine); err != nil {
		return &FileOperationError{Operation: "remove temporary archive", Path: c.receivePath(filename), Err: restore(err)}
	}
	return nil
}

func (c *Client) applyReceivedFileMetadata(filename string, file FileInfo) error {
	if file.Symlink != "" {
		return nil
	}
	root, err := c.receiveRoot()
	if err != nil {
		return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
	}
	defer root.Close()
	info, err := root.Lstat(filename)
	if err := c.validateReceiveFile(root, filename); err != nil {
		return err
	}
	if err != nil {
		return &FileOperationError{Operation: "inspect received file", Path: filename, Err: err}
	}
	if !info.Mode().IsRegular() {
		return &FileOperationError{Operation: "inspect received file", Path: filename, Err: fmt.Errorf("not a regular file")}
	}
	if !file.ModTime.IsZero() {
		if err := root.Chtimes(filename, file.ModTime, file.ModTime); err != nil {
			return &FileOperationError{Operation: "set modification time", Path: filename, Err: err}
		}
	}
	if c.Options.PreservePermissions {
		if err := root.Chmod(filename, file.Mode.Perm()); err != nil {
			return &FileOperationError{Operation: "set file permissions", Path: filename, Err: err}
		}
	}
	return nil
}

// Finalize the receiver's work before sending the success acknowledgement.
func (c *Client) finalizeRecipient() error {
	archiveEntryHashes := make(map[string][]byte)
	for i, file := range c.FilesToTransfer {
		if c.fileSkipped(i) || !c.fileFinished(i) {
			continue
		}
		filename := filepath.Join(file.FolderRemote, file.Name)
		if err := c.validateFinishedFile(i); err != nil {
			return err
		}
		if c.Options.Stdout {
			if err := c.withReceiverHeartbeat(func() error {
				return c.verifyReceivedFile(filename, file)
			}); err != nil {
				return err
			}
			if err := c.validateFinishedFile(i); err != nil {
				return err
			}
			if file.Size == 0 || file.Symlink != "" {
				continue
			}
			root, err := c.receiveRoot()
			if err != nil {
				return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
			}
			f, err := root.Open(filename)
			root.Close()
			if err != nil {
				return &FileOperationError{Operation: "open stdout payload", Path: filename, Err: err}
			}
			if err := c.ctxErr(); err != nil {
				return errors.Join(err, f.Close())
			}
			c.Options.ResumeState.markStdoutStarted()
			copyErr := utils.CopyToFileContext(c.stop.ctx, os.Stdout, f)
			if err := errors.Join(copyErr, f.Close()); err != nil {
				return &FileOperationError{Operation: "write stdout", Path: filename, Err: err}
			}
			continue
		}
		if !file.TempFile {
			continue
		}
		if err := c.withReceiverHeartbeat(func() error {
			return c.verifyReceivedFile(filename, file)
		}); err != nil {
			return err
		}
		if err := c.validateFinishedFile(i); err != nil {
			return err
		}
		relative, err := c.receiveRelativePath(filename)
		if err != nil {
			return &FileOperationError{Operation: "inspect temporary archive", Path: c.receivePath(filename), Err: err}
		}
		c.mutex.Lock()
		expectedArchive := c.finishedSnapshots[i]
		c.mutex.Unlock()
		if expectedArchive == nil {
			return &FileOperationError{Operation: "inspect temporary archive", Path: c.receivePath(filename), Err: fmt.Errorf("archive identity is unavailable")}
		}
		archiveRoot, err := c.receiveRoot()
		if err != nil {
			return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
		}
		extractErr := utils.UnzipDirectoryWithPathConflictsAndLimitsFromRoot(
			c.stop.ctx, ".", archiveRoot, relative, expectedArchive, c.stderr(), c.Options.Overwrite, c.Options.PreservePermissions,
			c.reserveDestinations, []map[string][]byte{archiveEntryHashes},
			func(paths []string, conflicts [][]int, resolver *utils.PathCaseResolver) (map[int]string, map[int]bool, error) {
				return c.resolvePathConflictGroups(paths, conflicts, resolver)
			},
			utils.ArchiveExtractionLimits{MaxArchiveBytes: c.Options.MaxArchiveBytes, MaxFileBytes: c.Options.MaxArchiveFileBytes, MaxTotalBytes: c.Options.MaxArchiveTotalBytes, MaxEntries: c.Options.MaxArchiveEntries},
			c.caseProbe)
		closeErr := archiveRoot.Close()
		if err := errors.Join(extractErr, closeErr); err != nil {
			if ctxErr := c.ctxErr(); ctxErr != nil {
				return ctxErr
			}
			return &FileOperationError{Operation: "extract archive", Path: filename, Err: err}
		}
		if err := c.withReceiverHeartbeat(func() error {
			return c.verifyReceivedFile(filename, file)
		}); err != nil {
			return err
		}
		if err := c.validateFinishedFile(i); err != nil {
			return err
		}
		if err := c.removeReceivedTempFile(i); err != nil {
			return err
		}
	}
	if !c.Options.Stdout {
		for i, file := range c.FilesToTransfer {
			if c.fileSkipped(i) || file.TempFile || !c.fileFinished(i) {
				continue
			}
			filename := filepath.Join(file.FolderRemote, file.Name)
			if err := c.validateFinishedFile(i); err != nil {
				return err
			}
			if err := c.withReceiverHeartbeat(func() error {
				return c.verifyReceivedFile(filename, file)
			}); err != nil {
				return err
			}
			if err := c.validateFinishedFile(i); err != nil {
				return err
			}
			if err := c.applyReceivedFileMetadata(filename, file); err != nil {
				return err
			}
		}
	}
	if err := utils.VerifyFileHashes(c.stop.ctx, ".", archiveEntryHashes); err != nil {
		return &FileOperationError{Operation: "verify extracted archive files", Path: ".", Err: err}
	}
	return nil
}

// Keep the control channel active while local verification or extraction
// finishes. Progress with a zero byte count is compatible with older peers.
func (c *Client) withReceiverHeartbeat(work func() error) error {
	ctx := c.stop.ctx
	finished := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-finished:
				done <- nil
				return
			case <-ctx.Done():
				done <- ctx.Err()
				return
			case <-ticker.C:
				if err := c.sendControlContext(ctx, message.Message{Type: message.TypeProgress}); err != nil {
					done <- err
					c.stop.Cancel()
					return
				}
				c.stop.touch()
			}
		}
	}()
	err := work()
	close(finished)
	return errors.Join(err, <-done)
}

func (c *Client) readOverwriteInput(prompt string) (string, error) {
	var input string
	var inputErr error
	err := c.withReceiverHeartbeat(func() error {
		input, inputErr = utils.ReadInputContext(c.stop.ctx, prompt)
		return c.stop.ctx.Err()
	})
	return input, errors.Join(inputErr, err)
}
