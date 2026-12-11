package utils

import (
	"context"
	"os"
	"testing"
)

func TestReadInputContextPreservesLinesForSubsequentPrompts(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteString("first response\nsecond response\n"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	originalStdin := os.Stdin
	os.Stdin = reader
	t.Cleanup(func() {
		os.Stdin = originalStdin
		reader.Close()
	})

	first, err := ReadInputContext(context.Background(), "")
	if err != nil {
		t.Fatalf("read first response: %v", err)
	}
	second, err := ReadInputContext(context.Background(), "")
	if err != nil {
		t.Fatalf("read second response: %v", err)
	}
	if first != "first response" || second != "second response" {
		t.Fatalf("responses = %q, %q", first, second)
	}
}
