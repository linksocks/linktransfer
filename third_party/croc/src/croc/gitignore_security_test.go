package croc

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGitSecurityTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("requires Git")
	}
	cmd := exec.Command(git, append([]string{"-C", dir}, args...)...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

func hasGitMetadataComponent(pathName string) bool {
	for _, component := range strings.Split(filepath.ToSlash(pathName), "/") {
		if component == ".git" {
			return true
		}
	}
	return false
}

func TestGetFilesInfoExcludesGitMetadata(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("requires Git")
	}
	root := t.TempDir()
	if output, err := exec.Command(git, "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, output)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("readme"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ignored.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ignored.txt"), []byte("ignored"), 0600); err != nil {
		t.Fatal(err)
	}

	files, _, _, err := GetFilesInfo([]string{root}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		pathName := filepath.Join(file.FolderRemote, file.Name)
		if hasGitMetadataComponent(pathName) {
			t.Errorf("Git metadata entered the transfer manifest: %s", pathName)
		}
	}

	explicit, _, _, err := GetFilesInfo([]string{filepath.Join(root, ".git", "config")}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(explicit) != 0 {
		t.Fatalf("explicit Git metadata selection was not excluded: %+v", explicit)
	}

	archives, _, _, err := GetFilesInfo([]string{root}, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(archives) != 1 {
		t.Fatalf("generated archives = %d, want 1", len(archives))
	}
	archivePath := filepath.Join(archives[0].FolderSource, archives[0].Name)
	defer os.Remove(archivePath)
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	for _, entry := range archive.File {
		if hasGitMetadataComponent(entry.Name) {
			t.Errorf("Git metadata entered generated archive: %s", entry.Name)
		}
	}
}

func TestGetFilesInfoKeepsOrdinaryUppercaseGitNamedDirectory(t *testing.T) {
	root := t.TempDir()
	runGitSecurityTest(t, root, "init", "-q")
	ordinary := filepath.Join(root, ".GIT")
	if err := os.Mkdir(ordinary, 0700); err != nil {
		if os.IsExist(err) {
			t.Skip("filesystem treats .GIT and .git as the same name")
		}
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ordinary, "notes.txt"), []byte("ordinary file"), 0600); err != nil {
		t.Fatal(err)
	}
	files, _, _, err := GetFilesInfo([]string{root}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, file := range files {
		if file.Name == "notes.txt" && strings.Contains(filepath.ToSlash(file.FolderRemote), ".GIT") {
			found = true
		}
	}
	if !found {
		t.Fatal("ordinary .GIT/notes.txt was excluded as Git metadata")
	}
}

func TestGitIgnoreParentIgnoredDirectoryWinsAtNestedRepositoryBoundary(t *testing.T) {
	root := t.TempDir()
	runGitSecurityTest(t, root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("nested/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	runGitSecurityTest(t, nested, "init", "-q")
	secret := filepath.Join(nested, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}

	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("requires Git")
	}
	check := exec.Command(git, "-C", root, "check-ignore", "-q", "--no-index", "--", "nested/secret.txt")
	if err := check.Run(); err != nil {
		t.Fatalf("Git did not ignore nested repository content: %v", err)
	}
	files, _, _, err := GetFilesInfo([]string{root}, false, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if filepath.Base(file.Name) == "secret.txt" || strings.Contains(filepath.ToSlash(file.FolderRemote), "/nested/") {
			t.Errorf("content beneath a parent-ignored nested repository was collected: %+v", file)
		}
	}
}

func TestGetFilesInfoExcludesSeparateGitDirectoryMarker(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("requires Git")
	}
	base := t.TempDir()
	worktree := filepath.Join(base, "worktree")
	gitDir := filepath.Join(base, "metadata")
	if err := os.Mkdir(worktree, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(git, "init", "-q", "--separate-git-dir", gitDir, worktree)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init --separate-git-dir: %v: %s", err, output)
	}
	if err := os.WriteFile(filepath.Join(worktree, "README.md"), []byte("readme"), 0600); err != nil {
		t.Fatal(err)
	}
	files, _, _, err := GetFilesInfo([]string{worktree}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if filepath.Base(file.Name) == ".git" {
			t.Errorf("worktree Git marker entered the transfer manifest: %+v", file)
		}
	}
}
