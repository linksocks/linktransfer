package utils

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestZipRejectsSameSizeSourceMutation(t *testing.T) {
	source := t.TempDir()
	name := filepath.Join(source, "data.txt")
	if err := os.WriteFile(name, []byte("old-data"), 0600); err != nil {
		t.Fatal(err)
	}
	before := time.Unix(1600000000, 0)
	if err := os.Chtimes(name, before, before); err != nil {
		t.Fatal(err)
	}
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unchanged", true: "changed"}[changed], func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "data.zip")
			file, err := os.Create(dest)
			if err != nil {
				t.Fatal(err)
			}
			err = ZipDirectoryToFileWithOutput(file, source, "project", func(path string, info os.FileInfo) bool {
				if path == name && changed {
					if err := os.WriteFile(name, []byte("new-data"), 0600); err != nil {
						t.Fatal(err)
					}
					after := before.Add(time.Hour)
					if err := os.Chtimes(name, after, after); err != nil {
						t.Fatal(err)
					}
				}
				return false
			}, io.Discard)
			if !changed && err != nil {
				t.Fatal(err)
			}
			if changed && err == nil {
				t.Fatal("same-size source change was accepted")
			}
			if changed {
				if _, err := os.Stat(dest); !os.IsNotExist(err) {
					t.Fatalf("incomplete archive remains: %v", err)
				}
			}
		})
	}
}

func TestZipCancellation(t *testing.T) {
	source := t.TempDir()
	name := filepath.Join(source, "data.txt")
	if err := os.WriteFile(name, []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dest := filepath.Join(t.TempDir(), "data.zip")
	file, err := os.Create(dest)
	if err != nil {
		t.Fatal(err)
	}
	err = ZipDirectoryToFileWithContext(ctx, file, source, "project", func(path string, info os.FileInfo) bool {
		if path == name {
			cancel()
		}
		return false
	}, io.Discard)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("archive cancellation result: %v", err)
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("canceled archive remains: %v", err)
	}
}

func TestCopyToFileContextCancellation(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- CopyToFileContext(ctx, w, strings.NewReader(strings.Repeat("a", 1<<20)))
	}()
	var data [1]byte
	if _, err := io.ReadFull(r, data[:]); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("output cancellation result: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked pipe did not respond to cancellation")
	}
}
