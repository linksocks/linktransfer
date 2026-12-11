package croc

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetFilesInfoGitIgnoreRelativePaths(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	for _, name := range []string{"private", "public"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name, "sample.txt"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("private/sample.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	for _, zipped := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "zip"}[zipped], func(t *testing.T) {
			files, _, _, err := GetFilesInfo([]string{root}, zipped, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			var paths []string
			for _, file := range files {
				if !zipped {
					paths = append(paths, filepath.ToSlash(filepath.Join(file.FolderRemote, file.Name)))
					continue
				}
				archivePath := filepath.Join(file.FolderSource, file.Name)
				defer os.Remove(archivePath)
				archive, err := zip.OpenReader(archivePath)
				if err != nil {
					t.Fatal(err)
				}
				for _, entry := range archive.File {
					paths = append(paths, entry.Name)
				}
				archive.Close()
			}
			if strings.Contains(strings.Join(paths, "\n"), "private/sample.txt") {
				t.Errorf("ignored path was included: %v", paths)
			}
			if !strings.Contains(strings.Join(paths, "\n"), "public/sample.txt") {
				t.Errorf("nonignored file was omitted: %v", paths)
			}
		})
	}
}

func TestGetFilesInfoZipDoesNotIncludeGeneratedArchives(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	subdir := filepath.Join(root, "data")
	if err := os.MkdirAll(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subdir, "payload.txt"), []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "existing.zip"), []byte("user file"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	files, _, _, err := GetFilesInfo([]string{subdir, root}, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("expected two archives, got %d", len(files))
	}
	for _, file := range files {
		defer os.Remove(filepath.Join(file.FolderSource, file.Name))
	}
	archive, err := zip.OpenReader(filepath.Join(files[1].FolderSource, files[1].Name))
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	foundExisting := false
	for _, entry := range archive.File {
		if filepath.Base(entry.Name) == files[0].Name || filepath.Base(entry.Name) == files[1].Name {
			t.Errorf("generated archive was included in another archive: %s", entry.Name)
		}
		if filepath.Base(entry.Name) == "existing.zip" {
			foundExisting = true
		}
	}
	if !foundExisting {
		t.Fatal("existing user-owned ZIP was omitted")
	}
}

func TestGetFilesInfoRejectsNamedPipes(t *testing.T) {
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skip("named pipes are not supported by this test environment")
	}
	root := t.TempDir()
	pipe := filepath.Join(root, "stream")
	if out, err := exec.Command(mkfifo, pipe).CombinedOutput(); err != nil {
		t.Skipf("cannot create named pipe: %v: %s", err, out)
	}
	for _, path := range []string{pipe, root} {
		if _, _, _, err := GetFilesInfo([]string{path}, false, false, nil); err == nil || !strings.Contains(err.Error(), "unsupported file type") {
			t.Errorf("GetFilesInfo(%q) error=%v, want unsupported file type", path, err)
		}
	}
	files, _, _, err := GetFilesInfo([]string{root}, false, false, []string{"stream"})
	if err != nil || len(files) != 0 {
		t.Fatalf("excluded named pipe: files=%v err=%v", files, err)
	}
}

func TestGetFilesInfoPrefersLiteralFilename(t *testing.T) {
	dir := t.TempDir()
	literal := filepath.Join(dir, "sample*.txt")
	if err := os.WriteFile(literal, []byte("literal"), 0600); err != nil {
		t.Skipf("filesystem does not support literal wildcard filenames: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sample-other.txt"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := GetFilesInfo([]string{literal}, false, false, nil)
	if err == nil || !strings.Contains(err.Error(), "filename contains characters unsupported on Windows") {
		t.Fatalf("literal filename was not rejected before glob expansion: %v", err)
	}
	if err := os.Remove(literal); err != nil {
		t.Fatal(err)
	}
	files, _, _, err := GetFilesInfo([]string{literal}, false, false, nil)
	if err != nil || len(files) != 1 || files[0].Name != "sample-other.txt" {
		t.Fatalf("non-literal glob did not select matching file: %+v (%v)", files, err)
	}
}
