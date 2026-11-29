package croc

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/message"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

// ResumeState retains overwrite authorization across attempts in one receive command.
type ResumeState struct {
	mu    sync.Mutex
	files map[string]string
}

func resumeIdentity(f FileInfo) string {
	return fmt.Sprintf("%d:%s", f.Size, hex.EncodeToString(f.Hash))
}

func (s *ResumeState) started(f FileInfo) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files == nil {
		s.files = make(map[string]string)
	}
	s.files[filepath.Join(f.FolderRemote, f.Name)] = resumeIdentity(f)
}
func (s *ResumeState) finished(f FileInfo) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.files, filepath.Join(f.FolderRemote, f.Name))
}
func (s *ResumeState) allows(f FileInfo) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files[filepath.Join(f.FolderRemote, f.Name)] == resumeIdentity(f)
}
func (c *Client) autoResumeAllowed(f FileInfo) bool {
	return c.Options.AutoResume && c.Options.ResumeState.allows(f)
}

func (c *Client) fileFinished(index int) bool {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	_, ok := c.FilesHasFinished[index]
	return ok
}
func (c *Client) markFileFinished(index int) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.FilesHasFinished[index] = struct{}{}
}

// Stdout transfers stage payloads in a private directory rather than using the
// sender's names in the user's output directory.
func (c *Client) prepareStdout() error {
	cwd, err := os.Getwd()
	if err != nil {
		return &FileOperationError{Operation: "resolve output directory", Path: ".", Err: err}
	}
	dir, err := os.MkdirTemp(cwd, ".lt-stdout-")
	if err != nil {
		return &FileOperationError{Operation: "create stdout staging directory", Path: cwd, Err: err}
	}
	c.stdoutDir = dir
	for i := range c.FilesToTransfer {
		c.FilesToTransfer[i].FolderRemote = filepath.Join(filepath.Base(dir), fmt.Sprint(i))
	}
	c.EmptyFoldersToTransfer = nil
	return nil
}

func (c *Client) cleanupReceiveFiles() error {
	c.mutex.Lock()
	var err error
	if c.CurrentFile != nil {
		err = c.fileOps.closeFile(c.CurrentFile, c.CurrentFile.Name())
		c.CurrentFile = nil
		c.CurrentFileIsClosed = true
	}
	c.mutex.Unlock()
	if c.stdoutDir != "" {
		err = errors.Join(err, os.RemoveAll(c.stdoutDir))
	}
	return err
}

// Finalize the receiver's work before sending the success acknowledgement.
func (c *Client) finalizeRecipient() error {
	for i, file := range c.FilesToTransfer {
		if !c.fileFinished(i) {
			continue
		}
		filename := filepath.Join(file.FolderRemote, file.Name)
		if c.Options.Stdout {
			if file.Size == 0 || file.Symlink != "" {
				continue
			}
			root, err := os.OpenRoot(".")
			if err != nil {
				return &FileOperationError{Operation: "open output directory", Path: ".", Err: err}
			}
			f, err := root.Open(filename)
			root.Close()
			if err != nil {
				return &FileOperationError{Operation: "open stdout payload", Path: filename, Err: err}
			}
			_, copyErr := io.Copy(os.Stdout, f)
			if err := errors.Join(copyErr, f.Close()); err != nil {
				return &FileOperationError{Operation: "write stdout", Path: filename, Err: err}
			}
			continue
		}
		if !file.TempFile {
			continue
		}
		if err := utils.UnzipDirectoryWithOutput(".", filename, c.stderr(), c.Options.Overwrite); err != nil {
			return &FileOperationError{Operation: "extract archive", Path: filename, Err: err}
		}
		if err := removeOutputPath(filename); err != nil {
			return err
		}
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
			}
		}
	}()
	err := work()
	close(finished)
	return errors.Join(err, <-done)
}
