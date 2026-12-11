package utils

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

func TestReadInputContextCancellation(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := readInputFile(ctx, reader)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled prompt: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled prompt did not release input")
	}

	ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := io.WriteString(writer, "yes\nno\n"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"yes", "no"} {
		got, err := readInputFile(ctx, reader)
		if err != nil || got != want {
			t.Fatalf("subsequent response = %q, %v; want %q", got, err, want)
		}
	}
}
