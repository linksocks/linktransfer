package linktransfer

import (
	"bytes"
	"testing"
)

func TestRandomCodeFromReader(t *testing.T) {
	got, err := randomCodeFrom(bytes.NewReader([]byte{0, 1, 2, 3, 4, 5, 6, 7}))
	if err != nil {
		t.Fatal(err)
	}
	if got != "0001020304050607" {
		t.Fatalf("randomCodeFrom() = %q, want %q", got, "0001020304050607")
	}
}

func TestRandomCodeFromReaderRejectsShortRead(t *testing.T) {
	if _, err := randomCodeFrom(bytes.NewReader([]byte{1, 2, 3})); err == nil {
		t.Fatal("randomCodeFrom() accepted an incomplete entropy read")
	}
}
