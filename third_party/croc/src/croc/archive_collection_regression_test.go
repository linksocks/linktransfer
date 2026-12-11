package croc

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

func TestGetFilesInfoRejectsPackedDirectoryConflict(t *testing.T) {
	file := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(file, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "child.txt"), []byte("child"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]string{{file, dir}, {dir, file}} {
		t.Run(filepath.Base(filepath.Dir(paths[0])), func(t *testing.T) {
			work := t.TempDir()
			t.Chdir(work)
			_, _, _, err := GetFilesInfoWithOutput(paths, true, false, nil, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "conflicting output path") {
				t.Errorf("expected extracted directory conflict, got %v", err)
			}
			entries, err := os.ReadDir(work)
			if err != nil || len(entries) != 0 {
				t.Errorf("failed selection left generated ZIP files: %v (%v)", entries, err)
			}
		})
	}
}

func TestGetFilesInfoZipLongDirectoryName(t *testing.T) {
	name := strings.Repeat("a", 250)
	dir := filepath.Join(t.TempDir(), name)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Skipf("filesystem does not support the long source name: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "child.txt"), []byte("child"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	files, _, _, err := GetFilesInfoWithOutput([]string{dir}, true, false, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("expected one generated archive, got %d", len(files))
	}
	archive, err := zip.OpenReader(filepath.Join(files[0].FolderSource, files[0].Name))
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for _, entry := range archive.File {
		if entry.Name == name+"/child.txt" {
			return
		}
	}
	t.Fatal("archive did not preserve the original directory name")
}

func TestGetFilesInfoZipDuplicateLongDirectoryNames(t *testing.T) {
	name := strings.Repeat("a", 250)
	var roots []string
	parents := []string{"source-parent-one", "source-parent-two"}
	for _, parent := range parents {
		dir := filepath.Join(t.TempDir(), parent, name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Skipf("filesystem does not support the long source name: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "child.txt"), []byte(parent), 0600); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, dir)
	}
	t.Chdir(t.TempDir())
	files, _, _, err := GetFilesInfoWithOutput(roots, true, false, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("expected two archives, got %d", len(files))
	}
	out := t.TempDir()
	for _, file := range files {
		if err := utils.UnzipDirectoryWithOutput(out, filepath.Join(file.FolderSource, file.Name), io.Discard); err != nil {
			t.Fatalf("extract renamed archive: %v", err)
		}
	}
	dirs, err := os.ReadDir(out)
	if err != nil || len(dirs) != 2 {
		t.Fatalf("expected two distinct extracted directories: %v (%v)", dirs, err)
	}
	found := make(map[string]bool)
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(out, dir.Name(), "child.txt"))
		if err != nil {
			t.Fatal(err)
		}
		found[string(data)] = true
	}
	for _, parent := range parents {
		if !found[parent] {
			t.Errorf("missing payload from %s", parent)
		}
	}
}

func TestGetFilesInfoRejectsZipPathBeyondReceiverDepthLimit(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project")
	parts := make([]string, 129)
	for i := range parts {
		parts[i] = "d"
	}
	deepDirectory := filepath.Join(append([]string{root}, parts...)...)
	if err := os.MkdirAll(deepDirectory, 0700); err != nil {
		t.Skipf("filesystem does not support the required directory depth: %v", err)
	}
	if err := os.WriteFile(filepath.Join(deepDirectory, "payload.txt"), []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}

	work := t.TempDir()
	t.Chdir(work)
	_, _, _, err := GetFilesInfoWithContext(context.Background(), []string{root}, true, false, nil, io.Discard, work)
	if err == nil || !strings.Contains(err.Error(), "output path exceeds 128 components") {
		t.Fatalf("GetFilesInfoWithContext() error = %v, want sender-side archive path depth rejection", err)
	}
	entries, readErr := os.ReadDir(work)
	if readErr != nil || len(entries) != 0 {
		t.Fatalf("failed ZIP collection left generated archives: %v (%v)", entries, readErr)
	}
}

func TestGetFilesInfoCountsActualFolders(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(filepath.Join(root, "filtered"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"keep.txt", "filtered/skip.txt"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte("file"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, folders, count, err := GetFilesInfo([]string{root}, false, false, []string{"skip.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || len(folders) != 0 || count != 1 {
		t.Fatalf("filtered selection: files=%d emptyFolders=%d directoryCount=%d", len(files), len(folders), count)
	}
	preview := buildTransferPreview(files, folders, count)
	if preview.Folders != 1 {
		t.Fatalf("preview reported a directory that is not transferred: %+v", preview)
	}
}

func TestGetFilesInfoCountsMergedFoldersOnce(t *testing.T) {
	roots := make([]string, 0, 2)
	for _, name := range []string{"a.txt", "b.txt"} {
		root := filepath.Join(t.TempDir(), "project")
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte("file"), 0600); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, root)
	}
	files, _, count, err := GetFilesInfo(roots, false, false, nil)
	if err != nil || len(files) != 2 || count != 1 {
		t.Fatalf("merged directory selection: files=%d directoryCount=%d err=%v", len(files), count, err)
	}
}

func TestPackedSelectionRejectsAmbiguousPathSeparators(t *testing.T) {
	if os.PathSeparator != '/' {
		t.Skip("literal backslash requires Unix")
	}
	for _, kind := range []string{"conflicting_file", "archive_root"} {
		t.Run(kind, func(t *testing.T) {
			rootName := "project"
			if kind == "archive_root" {
				rootName = "project\\nested"
			}
			root := filepath.Join(t.TempDir(), rootName)
			if err := os.MkdirAll(filepath.Join(root, "nested"), 0700); err != nil {
				t.Fatal(err)
			}
			names := []string{"nested/child.txt"}
			if kind == "conflicting_file" {
				names = append(names, "nested\\child.txt")
			}
			for _, name := range names {
				if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			work := t.TempDir()
			t.Chdir(work)
			_, _, _, err := GetFilesInfoWithOutput([]string{root}, true, false, nil, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "backslash") {
				t.Fatalf("expected ambiguous archive path error, got %v", err)
			}
			entries, err := os.ReadDir(work)
			if err != nil || len(entries) != 0 {
				t.Errorf("failed selection left generated ZIP files: %v (%v)", entries, err)
			}
		})
	}
}
