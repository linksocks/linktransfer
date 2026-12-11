package linktransfer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/croc"
)

func withWorkingDirectory(t *testing.T, dir string) {
	t.Helper()
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(original); err != nil {
			t.Error(err)
		}
	})
}

func TestGetFilesInfoCleansPartialZipOnError(t *testing.T) {
	workDir := t.TempDir()
	withWorkingDirectory(t, workDir)

	source := filepath.Join(workDir, "data")
	mustWriteFile(t, filepath.Join(source, "file.txt"), "payload")
	missing := filepath.Join(workDir, "missing")

	_, _, _, err := croc.GetFilesInfo([]string{source, missing}, true, false, nil)
	if err == nil {
		t.Fatal("GetFilesInfo() succeeded with a missing source")
	}
	matches, err := filepath.Glob(filepath.Join(workDir, "data*.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary archives remain after GetFilesInfo() failed: %v", matches)
	}
}

func TestGetFilesInfoZipCreatesUniqueArchivesForSameBaseName(t *testing.T) {
	workDir := t.TempDir()
	withWorkingDirectory(t, workDir)
	first := filepath.Join(workDir, "first", "data")
	second := filepath.Join(workDir, "second", "data")
	mustWriteFile(t, filepath.Join(first, "first.txt"), "first")
	mustWriteFile(t, filepath.Join(second, "second.txt"), "second")

	files, _, _, err := croc.GetFilesInfo([]string{first, second}, true, false, nil)
	if err != nil {
		t.Fatalf("GetFilesInfo() error = %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("GetFilesInfo() returned %d archives, want 2", len(files))
	}
	if files[0].Name == files[1].Name {
		t.Fatalf("temporary archive names collide: %q", files[0].Name)
	}
	for _, file := range files {
		archivePath := filepath.Join(file.FolderSource, file.Name)
		if err := os.Remove(archivePath); err != nil {
			t.Errorf("remove temporary archive %s: %v", file.Name, err)
		}
	}
}

func TestGetFilesInfoZipCreatesUniqueArchivesForCaseInsensitiveBaseNames(t *testing.T) {
	workDir := t.TempDir()
	withWorkingDirectory(t, workDir)
	first := filepath.Join(workDir, "first", "Data")
	second := filepath.Join(workDir, "second", "data")
	mustWriteFile(t, filepath.Join(first, "first.txt"), "first")
	mustWriteFile(t, filepath.Join(second, "second.txt"), "second")

	files, _, _, err := croc.GetFilesInfo([]string{first, second}, true, false, nil)
	if err != nil {
		t.Fatalf("GetFilesInfo() error = %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("GetFilesInfo() returned %d archives, want 2", len(files))
	}
	if strings.EqualFold(files[0].Name, files[1].Name) {
		t.Fatalf("temporary archive names collide on case-insensitive filesystems: %q", files[0].Name)
	}
	for _, file := range files {
		if err := os.Remove(filepath.Join(file.FolderSource, file.Name)); err != nil {
			t.Errorf("remove temporary archive %s: %v", file.Name, err)
		}
	}
}

func TestSendZipCleansTemporaryArchiveWhenTunnelStartupFails(t *testing.T) {
	workDir := t.TempDir()
	withWorkingDirectory(t, workDir)
	staging := t.TempDir()
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, staging)
	}

	source := filepath.Join(workDir, "data")
	mustWriteFile(t, filepath.Join(source, "file.txt"), "payload")

	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	cmd := newSendCmd(ctx)
	cmd.SetArgs([]string{
		"--zip",
		"--code", "zip-cleanup-regression",
		"--url", "ws://127.0.0.1:1",
		source,
	})
	if err := cmd.Execute(); err == nil {
		t.Fatal("send command unexpectedly succeeded without a relay server")
	}

	matches, err := filepath.Glob(filepath.Join(staging, "data*.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary archives remain after send failed: %v", matches)
	}
	if _, err := os.Stat(filepath.Join(workDir, "croc-marked-files.txt")); !os.IsNotExist(err) {
		t.Fatalf("unexpected temporary marker file: %v", err)
	}
}
