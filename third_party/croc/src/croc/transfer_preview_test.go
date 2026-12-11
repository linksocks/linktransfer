package croc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

func TestTransferPreviewDirectoryTree(t *testing.T) {
	files := []FileInfo{
		{Name: "sample.csv", FolderRemote: "project/data/", Size: 10},
		{Name: "README.md", FolderRemote: "./", Size: 5},
		{Name: "model.bin", FolderRemote: "project/models/", Size: 20},
		{Name: "notes.txt", FolderRemote: "project/data/", Size: 5},
	}
	preview := buildTransferPreview(files, []FileInfo{{FolderRemote: "project/empty/"}}, 4)
	var output bytes.Buffer
	writeTransferPreview(&output, preview, false, 88)
	want := "Transfer: 4 files, 4 folders (40 B)\n" +
		"  project/\n    data/\n      sample.csv\n      notes.txt\n    models/\n      model.bin\n    empty/\n  README.md\n"
	if output.String() != want {
		t.Fatalf("preview:\n%s\nwant:\n%s", output.String(), want)
	}
}

func TestTransferPreviewBounds(t *testing.T) {
	files := make([]FileInfo, 100000)
	files[0] = FileInfo{Name: strings.Repeat("文", 500), FolderRemote: "project/data/", Size: 1}
	files[1] = FileInfo{Name: "hidden.txt", FolderRemote: "project/a/b/c/d/e/", Size: 1}
	for i := 2; i < len(files); i++ {
		files[i] = FileInfo{Name: fmt.Sprintf("file-%06d.txt", i), FolderRemote: "project/data/", Size: 1}
	}
	preview := buildTransferPreview(files, nil, 7)
	if preview.Files != len(files) || preview.Bytes != int64(len(files)) || len(preview.Entries) != maxPreviewRows {
		t.Fatalf("unexpected preview counts: %+v", preview)
	}
	var output bytes.Buffer
	writeTransferPreview(&output, preview, false, 48)
	result := output.String()
	if !utf8.ValidString(result) || strings.Contains(result, "hidden.txt") || !strings.Contains(result, "c/ …") {
		t.Fatalf("invalid depth truncation: %q", result)
	}
	if strings.Count(result, "\n") > maxPreviewRows+2 {
		t.Fatalf("too many preview lines: %q", result)
	}
	shown := 0
	for _, entry := range preview.Entries {
		if !entry.Directory {
			shown++
		}
		if entry.Depth >= maxPreviewDepth {
			t.Fatalf("unbounded directory depth: %+v", entry)
		}
	}
	if !strings.Contains(result, fmt.Sprintf("%d more files", len(files)-shown)) {
		t.Fatalf("incorrect omission count: %q", result)
	}
	for _, line := range strings.Split(result, "\n") {
		if strings.HasPrefix(line, "  ") && !strings.Contains(line, "more files") && uniseg.StringWidth(line) > 48 {
			t.Fatalf("line wider than terminal: %q", line)
		}
	}
	raw, err := json.Marshal(preview)
	if err != nil || len(raw) > 10<<10 {
		t.Fatalf("unbounded preview metadata: bytes=%d err=%v", len(raw), err)
	}
}

func TestTransferPreviewSanitizesNames(t *testing.T) {
	preview := transferPreview{Files: 1000, Entries: make([]previewEntry, 1000)}
	for i := range preview.Entries {
		preview.Entries[i] = previewEntry{Name: "file\x1b[2J\n\r\t\u202e" + strings.Repeat("界", 1000)}
	}
	var output bytes.Buffer
	writeTransferPreview(&output, preview, false, 36)
	if strings.ContainsAny(output.String(), "\x1b\r\t\u202e") || !utf8.ValidString(output.String()) {
		t.Fatalf("unsafe preview: %q", output.String())
	}
	if strings.Count(output.String(), "\n") != maxPreviewRows+2 || !strings.Contains(output.String(), fmt.Sprintf("%d more files", 1000-maxPreviewRows)) {
		t.Fatalf("preview was not capped: %q", output.String())
	}
	for _, line := range strings.Split(output.String(), "\n")[1 : maxPreviewRows+1] {
		if uniseg.StringWidth(line) > 36 || !strings.HasSuffix(line, "…") {
			t.Errorf("long name not clipped: %q", line)
		}
	}
	text := previewText("a"+strings.Repeat("\u0301", 5000), 36)
	if len(text) > maxPreviewNameBytes || !strings.HasSuffix(text, "…") {
		t.Fatalf("unbounded combining characters: %d bytes", len(text))
	}
}

func TestTransferPreviewLabelsSenderProvidedArchiveContentsUnverified(t *testing.T) {
	preview := transferPreview{
		Files: 2, Folders: 1, Archives: 1, Bytes: 128, Unverified: true,
		Entries: []previewEntry{{Name: "project", Directory: true, Packed: true}},
	}
	var output bytes.Buffer
	writeTransferPreview(&output, preview, false, 88)
	if !strings.Contains(output.String(), "supplied by sender; not verified yet") {
		t.Fatalf("sender-provided archive preview was not marked unverified: %q", output.String())
	}
}

func TestTransferPreviewPackedContents(t *testing.T) {
	source := filepath.Join(t.TempDir(), "project")
	for _, name := range []string{"data/sample.csv", "data/skip.txt", "README.md"} {
		filename := filepath.Join(source, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(source, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	files, folders, count, err := GetFilesInfoWithOutput([]string{source}, true, false, []string{"skip.txt"}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	preview := buildTransferPreview(files, folders, count)
	if preview.Files != 2 || preview.Folders != 3 || preview.Archives != 1 || len(files) != 1 || preview.Bytes != files[0].Size {
		t.Fatalf("incorrect packed summary: %+v", preview)
	}
	var output bytes.Buffer
	writeTransferPreview(&output, preview, false, 88)
	for _, want := range []string{"project/ [ZIP]", "ZIP: 1 packed archive", "    data/\n      sample.csv", "    README.md", "    empty/"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("preview missing %q:\n%s", want, output.String())
		}
	}
	if strings.Contains(output.String(), "skip.txt") || strings.Contains(output.String(), files[0].Name) {
		t.Errorf("preview contains excluded or temporary file: %q", output.String())
	}
	ordinary := buildTransferPreview([]FileInfo{{Name: "user.zip", Size: 50}}, nil, 0)
	if ordinary.Archives != 0 || ordinary.Files != 1 {
		t.Fatalf("ordinary ZIP misclassified: %+v", ordinary)
	}
}
