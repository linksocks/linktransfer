package utils

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestHashRootFileCtxMatchesPathHashForAllAlgorithms(t *testing.T) {
	rootPath := t.TempDir()
	name := "payload.bin"
	payload := bytes.Repeat([]byte("linktransfer-root-hash-"), 8192)
	if err := os.WriteFile(filepath.Join(rootPath, name), payload, 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	for _, algorithm := range []string{"imohash", "md5", "xxhash", "highway"} {
		t.Run(algorithm, func(t *testing.T) {
			want, err := HashFileCtx(context.Background(), filepath.Join(rootPath, name), algorithm)
			if err != nil {
				t.Fatal(err)
			}
			got, err := HashRootFileCtx(context.Background(), root, name, algorithm)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("root hash = %x, want %x", got, want)
			}
		})
	}
}

func TestHashRootFileCtxPreservesSymlinkHashSemantics(t *testing.T) {
	rootPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(rootPath, "target.txt"), []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.txt", filepath.Join(rootPath, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	want, err := HashFileCtx(context.Background(), filepath.Join(rootPath, "link"), "xxhash")
	if err != nil {
		t.Fatal(err)
	}
	got, err := HashRootFileCtx(context.Background(), root, "link", "xxhash")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("root symlink hash = %x, want %x", got, want)
	}
}

func TestHashRootFileCtxCannotEscapeThroughSymlinkParent(t *testing.T) {
	rootPath := t.TempDir()
	outsidePath := t.TempDir()
	if err := os.WriteFile(filepath.Join(outsidePath, "secret.txt"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsidePath, filepath.Join(rootPath, "outside")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if _, err := HashRootFileCtx(context.Background(), root, "outside/secret.txt", "xxhash"); err == nil {
		t.Fatal("HashRootFileCtx followed a parent symlink outside the root")
	}
}
