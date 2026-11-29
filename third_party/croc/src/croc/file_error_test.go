package croc

import (
	"errors"
	"io"
	"os"
	"testing"
)

func TestReceiverFileOperationsPreserveWriteError(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "write-error-")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	cause := errors.New("disk is full")
	ops := defaultReceiverFileOperations()
	ops.writeAt = func(*os.File, []byte, int64) (int, error) {
		return 0, cause
	}

	err = ops.writeChunk(file, file.Name(), []byte("payload"), 0)
	var fileErr *FileOperationError
	if !errors.As(err, &fileErr) {
		t.Fatalf("writeChunk() error = %v, want FileOperationError", err)
	}
	if fileErr.Operation != "write file" || fileErr.Path != file.Name() {
		t.Fatalf("FileOperationError = %+v", fileErr)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("writeChunk() error = %v, want cause %v", err, cause)
	}
}

func TestReceiverFileOperationsDetectShortWrite(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "short-write-")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	ops := defaultReceiverFileOperations()
	ops.writeAt = func(_ *os.File, data []byte, _ int64) (int, error) {
		return len(data) - 1, nil
	}

	err = ops.writeChunk(file, file.Name(), []byte("payload"), 0)
	if !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("writeChunk() error = %v, want io.ErrShortWrite", err)
	}
}

func TestReceiverFileOperationsPreserveCloseError(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "close-error-")
	if err != nil {
		t.Fatal(err)
	}

	cause := errors.New("flush failed")
	ops := defaultReceiverFileOperations()
	ops.close = func(file *os.File) error {
		_ = file.Close()
		return cause
	}

	err = ops.closeFile(file, file.Name())
	var fileErr *FileOperationError
	if !errors.As(err, &fileErr) {
		t.Fatalf("closeFile() error = %v, want FileOperationError", err)
	}
	if fileErr.Operation != "close file" || fileErr.Path != file.Name() {
		t.Fatalf("FileOperationError = %+v", fileErr)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("closeFile() error = %v, want cause %v", err, cause)
	}
}
