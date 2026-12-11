package croc

import "testing"

func TestSanitizeSenderPathsRejectsNegativeFileSize(t *testing.T) {
	files := []FileInfo{{Name: "payload.bin", FolderRemote: ".", Size: -1}}
	if err := sanitizeSenderPaths(files, nil); err == nil {
		t.Fatal("sanitizeSenderPaths accepted a negative file size")
	}
}

func TestSanitizeSenderPathsAcceptsEmptyFile(t *testing.T) {
	files := []FileInfo{{Name: "empty.bin", FolderRemote: ".", Size: 0}}
	if err := sanitizeSenderPaths(files, nil); err != nil {
		t.Fatalf("sanitizeSenderPaths rejected a valid empty file: %v", err)
	}
}
