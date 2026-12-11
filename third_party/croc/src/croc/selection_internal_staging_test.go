package croc

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

func TestGetFilesInfoExcludesInternalStagingArtifacts(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("TMPDIR", root)
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}

	state := &ResumeState{}
	archiveDir, err := state.archiveStagingDir()
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{
		Options:         Options{ResumeState: state},
		FilesToTransfer: []FileInfo{{Name: "payload.zip", FolderRemote: "./", TempFile: true}},
	}
	if err := client.prepareArchiveStaging(); err != nil {
		t.Fatal(err)
	}
	archivePayload := filepath.Join(root, client.FilesToTransfer[0].FolderRemote, client.FilesToTransfer[0].Name)
	if err := os.MkdirAll(filepath.Dir(archivePayload), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archivePayload, []byte("archive payload"), 0600); err != nil {
		t.Fatal(err)
	}

	stdoutClient := &Client{FilesToTransfer: []FileInfo{{Name: "payload"}}}
	if err := stdoutClient.prepareStdout(); err != nil {
		t.Fatal(err)
	}
	stdoutPayload := filepath.Join(stdoutClient.stdoutDir, "0", "payload")
	if err := os.MkdirAll(filepath.Dir(stdoutPayload), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stdoutPayload, []byte("stdout payload"), 0600); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(stdoutClient.stdoutDir)
	defer state.Close()

	extractTemp := filepath.Join(root, "project", ".lt-extract-"+strings.Repeat("a", 32))
	if err := os.MkdirAll(filepath.Dir(extractTemp), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extractTemp, []byte("partial extracted file"), 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(extractTemp)

	files, _, _, err := GetFilesInfo([]string{root}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	var selected []string
	for _, file := range files {
		selected = append(selected, filepath.Join(file.FolderSource, file.Name))
	}
	if len(selected) != 1 || selected[0] != filepath.Join(root, "keep.txt") {
		t.Fatalf("internal staging artifacts entered the transfer manifest: %v (archive dir %s)", selected, archiveDir)
	}
	nested, _, _, err := GetFilesInfo([]string{archivePayload}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(nested) != 0 {
		t.Fatalf("explicit file selection inside an internal staging directory was accepted: %+v", nested)
	}

	archives, _, _, err := GetFilesInfo([]string{root}, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(archives) != 1 || !archives[0].TempFile {
		t.Fatalf("expected one generated archive, got %+v", archives)
	}
	archivePath := filepath.Join(archives[0].FolderSource, archives[0].Name)
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, entry := range reader.File {
		if utils.IsInternalTransferArtifactName(filepath.Base(entry.Name)) {
			t.Fatalf("internal staging artifact entered generated ZIP: %s", entry.Name)
		}
	}
}
