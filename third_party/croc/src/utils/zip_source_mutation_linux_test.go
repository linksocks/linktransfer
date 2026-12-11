//go:build linux

package utils

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestZipRejectsSameSnapshotSourceMutationDuringRead(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "project")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	payload := filepath.Join(source, "large.bin")
	const size = 128 << 20
	file, err := os.Create(payload)
	if err != nil {
		t.Fatal(err)
	}
	block := bytes.Repeat([]byte{'A'}, 1<<20)
	for i := 0; i < size/(1<<20); i++ {
		if _, err := file.Write(block); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(payload)
	if err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(root, "payload.zip")
	archive, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- ZipDirectoryToFileWithContext(context.Background(), archive, source, "project", nil, io.Discard)
	}()
	mutated := false
	sawHighPosition := false
	sawReset := false
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Microsecond)
	defer ticker.Stop()
	for !mutated {
		select {
		case err := <-done:
			t.Fatalf("archive completed before source mutation: %v", err)
		case <-deadline.C:
			t.Fatal("did not observe the source file being read")
		case <-ticker.C:
			entries, err := os.ReadDir("/proc/self/fd")
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				fdPath := filepath.Join("/proc/self/fd", entry.Name())
				target, err := os.Readlink(fdPath)
				if err != nil || target != payload {
					continue
				}
				data, err := os.ReadFile(filepath.Join("/proc/self/fdinfo", entry.Name()))
				if err != nil {
					continue
				}
				for _, line := range strings.Split(string(data), "\n") {
					if !strings.HasPrefix(line, "pos:") {
						continue
					}
					position, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "pos:")), 10, 64)
					if position > size/2 {
						sawHighPosition = true
						continue
					}
					if sawHighPosition && position < 1<<20 {
						sawReset = true
						continue
					}
					if !sawReset || position < 1<<20 || position >= size/2 {
						continue
					}
					writer, err := os.OpenFile(payload, os.O_WRONLY, 0)
					if err != nil {
						t.Fatal(err)
					}
					tail := bytes.Repeat([]byte{'C'}, size/2)
					if _, err := writer.WriteAt(tail, size/2); err != nil {
						t.Fatal(err)
					}
					if err := writer.Close(); err != nil {
						t.Fatal(err)
					}
					if err := os.Chtimes(payload, before.ModTime(), before.ModTime()); err != nil {
						t.Fatal(err)
					}
					mutated = true
					break
				}
			}
		}
	}
	if err := <-done; err == nil {
		t.Fatal("same-inode, same-size, same-mtime source mutation was accepted")
	}
	if _, err := os.Lstat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("incomplete archive remains: %v", err)
	}
}
func TestZipRejectsSameSnapshotMutationDuringSecondHash(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "project")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	payload := filepath.Join(source, "large.bin")
	const size = 128 << 20
	file, err := os.Create(payload)
	if err != nil {
		t.Fatal(err)
	}
	block := bytes.Repeat([]byte{'A'}, 1<<20)
	for i := 0; i < size/(1<<20); i++ {
		if _, err := file.Write(block); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(payload)
	if err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(root, "payload.zip")
	archive, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- ZipDirectoryToFileWithContext(context.Background(), archive, source, "project", nil, io.Discard)
	}()
	mutated := false
	deadline := time.NewTimer(15 * time.Second)
	sawHighPosition := false
	sawReset := false
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Microsecond)
	defer ticker.Stop()
	for !mutated {
		select {
		case err := <-done:
			t.Fatalf("archive completed before source mutation: %v", err)
		case <-deadline.C:
			t.Fatal("did not observe the initial source hash")
		case <-ticker.C:
			entries, err := os.ReadDir("/proc/self/fd")
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				fdPath := filepath.Join("/proc/self/fd", entry.Name())
				target, err := os.Readlink(fdPath)
				if err != nil || target != payload {
					continue
				}
				data, err := os.ReadFile(filepath.Join("/proc/self/fdinfo", entry.Name()))
				if err != nil {
					continue
				}
				for _, line := range strings.Split(string(data), "\n") {
					if !strings.HasPrefix(line, "pos:") {
						continue
					}
					position, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "pos:")), 10, 64)
					if position > size/2 {
						sawHighPosition = true
						continue
					}
					if sawHighPosition && position < 1<<20 {
						sawReset = true
						continue
					}
					if !sawReset || position < 1<<20 || position >= size/2 {
						continue
					}
					writer, err := os.OpenFile(payload, os.O_WRONLY, 0)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := writer.WriteAt(bytes.Repeat([]byte{'C'}, size/2), size/2); err != nil {
						t.Fatal(err)
					}
					if err := writer.Close(); err != nil {
						t.Fatal(err)
					}
					if err := os.Chtimes(payload, before.ModTime(), before.ModTime()); err != nil {
						t.Fatal(err)
					}
					mutated = true
					break
				}
			}
		}
	}
	if err := <-done; err == nil {
		t.Fatal("mutation during initial source hashing was accepted")
	}
	if _, err := os.Lstat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("incomplete archive remains: %v", err)
	}
}
