package croc

import (
	"bytes"
	"strings"
	"testing"
)

func TestGeneratePAKESalt(t *testing.T) {
	want := []byte{0, 1, 2, 3, 4, 5, 6, 7}
	got, err := generatePAKESalt(bytes.NewReader(want))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("generatePAKESalt() = %v, want %v", got, want)
	}
}

func TestGeneratePAKESaltRejectsIncompleteEntropy(t *testing.T) {
	got, err := generatePAKESalt(bytes.NewReader([]byte{1, 2, 3}))
	if err == nil {
		t.Fatalf("generatePAKESalt() returned %v without an error for incomplete entropy", got)
	}
	if !strings.Contains(err.Error(), "can't generate random numbers") {
		t.Fatalf("generatePAKESalt() error = %v, want random source failure", err)
	}
}
