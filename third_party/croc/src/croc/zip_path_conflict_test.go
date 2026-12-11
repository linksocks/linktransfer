package croc

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func prepareCaseConflictZip(t *testing.T, source string) ([]FileInfo, []FileInfo, int, string, string) {
	t.Helper()
	files, folders, total, err := GetFilesInfo([]string{source}, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || !files[0].TempFile {
		t.Fatalf("expected one temporary archive, got %+v", files)
	}
	archivePath := filepath.Join(files[0].FolderSource, files[0].Name)
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	var entries []string
	for _, entry := range archive.File {
		if !entry.FileInfo().IsDir() {
			entries = append(entries, filepath.FromSlash(entry.Name))
		}
	}
	if len(entries) != 2 {
		t.Fatalf("expected two archive files, got %v", entries)
	}
	return files, folders, total, entries[0], entries[1]
}

func sendAndReceivePrepared(t *testing.T, sender, receiver *Client, files, folders []FileInfo, total int) {
	t.Helper()
	var wg sync.WaitGroup
	var sendErr, recvErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		sendErr = sender.Send(files, folders, total)
	}()
	time.Sleep(100 * time.Millisecond)
	wg.Add(1)
	go func() {
		defer wg.Done()
		recvErr = receiver.Receive()
	}()
	wg.Wait()
	if sendErr != nil || recvErr != nil {
		t.Fatalf("transfer failed: sender=%v receiver=%v", sendErr, recvErr)
	}
}

func TestCrocZipCaseInsensitiveParentDirectoryMapsBothFilesToOneDirectory(t *testing.T) {
	sender, receiver := newCaseConflictPair(t, "8671", false)
	source := t.TempDir()
	requireCaseSensitiveDirectory(t, source)
	if err := os.Mkdir(filepath.Join(source, "Project"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(source, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		filepath.Join("Project", "a.txt"): "first",
		filepath.Join("project", "b.txt"): "second",
	} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(t.TempDir())
	files, folders, total, firstPath, laterPath := prepareCaseConflictZip(t, source)
	sendAndReceivePrepared(t, sender, receiver, files, folders, total)
	firstDir := filepath.Dir(firstPath)
	laterDir := filepath.Dir(laterPath)
	for name, want := range map[string]string{
		filepath.Base(firstPath): "first",
		filepath.Base(laterPath): "second",
	} {
		data, err := os.ReadFile(filepath.Join(firstDir, name))
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v; want %q", name, data, err, want)
		}
	}
	if firstDir != laterDir {
		if _, err := os.Stat(laterDir); !os.IsNotExist(err) {
			t.Fatalf("ZIP extraction created a second case-equivalent directory: %v", err)
		}
	}
}
func TestCrocZipCaseConflictOverwriteKeepsLaterEntry(t *testing.T) {
	sender, receiver := newCaseConflictPair(t, "8661", true)
	source := makeCaseConflictSource(t)
	target := t.TempDir()
	t.Chdir(target)
	files, folders, total, firstPath, laterPath := prepareCaseConflictZip(t, source)
	sendAndReceivePrepared(t, sender, receiver, files, folders, total)

	data, err := os.ReadFile(laterPath)
	want := "first"
	if filepath.Base(laterPath) == "README.TXT" {
		want = "later"
	}
	if err != nil || string(data) != want {
		t.Fatalf("later archive entry %s = %q, %v; want %q", laterPath, data, err, want)
	}
	if _, err := os.Stat(firstPath); !os.IsNotExist(err) {
		t.Fatalf("earlier archive entry was also extracted: %v", err)
	}
}

func TestCrocZipCaseConflictPromptAndRename(t *testing.T) {
	sender, receiver := newCaseConflictPair(t, "8663", false)
	source := makeCaseConflictSource(t)
	target := t.TempDir()
	t.Chdir(target)
	files, folders, total, firstPath, laterPath := prepareCaseConflictZip(t, source)
	output := withPromptIO(t, "r\nREADME-copy.txt\n", func(_ *os.File) {
		sendAndReceivePrepared(t, sender, receiver, files, folders, total)
	})
	if !strings.Contains(strings.ToLower(output), "path conflicts") {
		t.Fatalf("ZIP path conflict did not show the dedicated prompt: %q", output)
	}
	if strings.Contains(output, "Overwrite '") {
		t.Fatalf("ZIP path conflict was shown as an overwrite prompt: %q", output)
	}
	firstData, err := os.ReadFile(firstPath)
	firstWant := "first"
	if filepath.Base(firstPath) == "README.TXT" {
		firstWant = "later"
	}
	if err != nil || string(firstData) != firstWant {
		t.Fatalf("first archive entry = %q, %v; want %q", firstData, err, firstWant)
	}
	renamedPath := filepath.Join(filepath.Dir(laterPath), "README-copy.txt")
	renamedData, err := os.ReadFile(renamedPath)
	laterWant := "first"
	if filepath.Base(laterPath) == "README.TXT" {
		laterWant = "later"
	}
	if err != nil || string(renamedData) != laterWant {
		t.Fatalf("renamed archive entry = %q, %v; want %q", renamedData, err, laterWant)
	}
}
