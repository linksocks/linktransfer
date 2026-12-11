package croc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

func TestGetFilesInfoZipStoresTemporaryArchiveContentHash(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "data")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "file.txt"), []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	files, _, _, err := GetFilesInfo([]string{source}, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || !files[0].TempFile {
		t.Fatalf("GetFilesInfo() returned unexpected files: %+v", files)
	}
	if len(files[0].tempContentHash) == 0 || files[0].tempHashAlgorithm != "xxhash" {
		t.Fatalf("generated archive has no cleanup content identity: hash=%x algorithm=%q", files[0].tempContentHash, files[0].tempHashAlgorithm)
	}
	if err := RemoveTemporaryFile(files[0]); err != nil {
		t.Fatalf("RemoveTemporaryFile() error = %v", err)
	}
}

func TestRemoveTemporaryFilePreservesReplacedGeneratedArchive(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "generated.zip")
	if err := os.WriteFile(path, []byte("generated archive"), 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	file := FileInfo{Name: filepath.Base(path), FolderSource: root, TempFile: true, sourceInfo: original}
	saved := filepath.Join(root, "saved-generated.zip")
	if err := os.Rename(path, saved); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("user replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveTemporaryFile(file); err == nil {
		t.Fatal("RemoveTemporaryFile accepted a replacement at the generated archive path")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "user replacement" {
		t.Fatalf("replacement file was removed or changed: %q (%v)", got, err)
	}
	got, err = os.ReadFile(saved)
	if err != nil || string(got) != "generated archive" {
		t.Fatalf("original generated archive was lost: %q (%v)", got, err)
	}
}

func TestRemoveTemporaryFilePreservesModifiedGeneratedArchive(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "generated.zip")
	if err := os.WriteFile(path, []byte("generated archive"), 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	file := FileInfo{Name: filepath.Base(path), FolderSource: root, TempFile: true, sourceInfo: original}
	if err := os.WriteFile(path, []byte("user modified archive with additional content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveTemporaryFile(file); err == nil {
		t.Fatal("RemoveTemporaryFile accepted a modified generated archive")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "user modified archive with additional content" {
		t.Fatalf("modified archive was removed or changed: %q (%v)", got, err)
	}
}

func TestRemoveTemporaryFilePreservesSameSnapshotContentModification(t *testing.T) {
	rootPath := t.TempDir()
	path := filepath.Join(rootPath, "generated.zip")
	if err := os.WriteFile(path, []byte("generated archive"), 0600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	expectedHash, err := utils.HashRootFileCtx(context.Background(), root, filepath.Base(path), "xxhash")
	closeErr := root.Close()
	if err := errors.Join(err, closeErr); err != nil {
		t.Fatal(err)
	}
	file := FileInfo{Name: filepath.Base(path), FolderSource: rootPath, TempFile: true, sourceInfo: original, tempContentHash: expectedHash, tempHashAlgorithm: "xxhash"}
	if err := os.WriteFile(path, []byte("corrupted archive"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, original.ModTime(), original.ModTime()); err != nil {
		t.Fatal(err)
	}
	modified, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !utils.SameFileSnapshot(original, modified) {
		t.Fatal("test setup did not preserve the original file snapshot")
	}
	if err := RemoveTemporaryFile(file); err == nil {
		t.Fatal("RemoveTemporaryFile accepted content changed without a snapshot change")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "corrupted archive" {
		t.Fatalf("modified generated archive was removed or changed: %q (%v)", got, err)
	}
}

func TestRemoveTemporaryFilePreservesArchiveWithoutContentHash(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "generated.zip")
	if err := os.WriteFile(path, []byte("generated archive"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	file := FileInfo{Name: filepath.Base(path), FolderSource: root, TempFile: true, sourceInfo: info}
	if err := RemoveTemporaryFile(file); err == nil {
		t.Fatal("RemoveTemporaryFile deleted an archive without a verified content hash")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "generated archive" {
		t.Fatalf("archive without a content hash was removed or changed: %q (%v)", got, err)
	}
}

func TestRemoveTemporaryFileRemovesOwnedGeneratedArchive(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "generated.zip")
	if err := os.WriteFile(path, []byte("generated archive"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	expectedHash, hashErr := utils.HashRootFileCtx(context.Background(), rootDir, filepath.Base(path), "xxhash")
	closeErr := rootDir.Close()
	if err := errors.Join(hashErr, closeErr); err != nil {
		t.Fatal(err)
	}
	file := FileInfo{Name: filepath.Base(path), FolderSource: root, TempFile: true, sourceInfo: info, tempContentHash: expectedHash, tempHashAlgorithm: "xxhash"}
	if err := RemoveTemporaryFile(file); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("owned generated archive was not removed: %v", err)
	}
}
