package utils

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestReadInputContextCanCancelAfterPartialLine(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	originalStdin := os.Stdin
	os.Stdin = reader
	t.Cleanup(func() {
		os.Stdin = originalStdin
		reader.Close()
		writer.Close()
	})
	if _, err := writer.WriteString("partial response"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := ReadInputContext(ctx, "")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ReadInputContext() error = %v, want context deadline exceeded", err)
		}
	case <-time.After(time.Second):
		reader.Close()
		t.Fatal("ReadInputContext() did not stop after context cancellation")
	}
}
