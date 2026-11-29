package croc

import (
	"fmt"
	"io"
	"os"
)

// FileOperationError identifies a local filesystem operation that failed during a transfer.
type FileOperationError struct {
	Operation string
	Path      string
	Err       error
}

func (e *FileOperationError) Error() string {
	if e.Path == "" {
		return fmt.Sprintf("could not %s: %v", e.Operation, e.Err)
	}
	return fmt.Sprintf("could not %s %s: %v", e.Operation, e.Path, e.Err)
}

func (e *FileOperationError) Unwrap() error {
	return e.Err
}

type receiverFileOperations struct {
	writeAt func(*os.File, []byte, int64) (int, error)
	close   func(*os.File) error
}

func defaultReceiverFileOperations() receiverFileOperations {
	return receiverFileOperations{
		writeAt: (*os.File).WriteAt,
		close:   (*os.File).Close,
	}
}

func (ops receiverFileOperations) writeChunk(file *os.File, filePath string, data []byte, offset int64) error {
	writeAt := ops.writeAt
	if writeAt == nil {
		writeAt = (*os.File).WriteAt
	}
	n, err := writeAt(file, data, offset)
	if err != nil {
		return &FileOperationError{Operation: "write file", Path: filePath, Err: err}
	}
	if n != len(data) {
		return &FileOperationError{Operation: "write file", Path: filePath, Err: io.ErrShortWrite}
	}
	return nil
}

func (ops receiverFileOperations) closeFile(file *os.File, filePath string) error {
	if file == nil {
		return nil
	}
	closeFile := ops.close
	if closeFile == nil {
		closeFile = (*os.File).Close
	}
	if err := closeFile(file); err != nil {
		return &FileOperationError{Operation: "close file", Path: filePath, Err: err}
	}
	return nil
}
