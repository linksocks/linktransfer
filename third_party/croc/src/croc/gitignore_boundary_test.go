package croc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGitIgnoreRepositoryBoundary(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("requires Git for differential testing")
	}
	for _, kind := range []string{"ordinary", "repository", "worktree", "separate_git_dir", "fake_git_file"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			config := filepath.Join(t.TempDir(), "config")
			if err := os.WriteFile(config, nil, 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("GIT_CONFIG_GLOBAL", config)
			runGit := func(dir string, args ...string) {
				t.Helper()
				if out, err := exec.Command(git, append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
					t.Fatal(err, string(out))
				}
			}
			runGit(root, "init", "-q")
			if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.txt\n"), 0600); err != nil {
				t.Fatal(err)
			}
			project := filepath.Join(root, "project")
			switch kind {
			case "worktree":
				repo := t.TempDir()
				runGit(repo, "init", "-q")
				runGit(repo, "-c", "user.email=test@example.com", "-c", "user.name=Test", "commit", "--allow-empty", "-qm", "initial")
				runGit(repo, "worktree", "add", "-qb", "test-worktree", project)
			default:
				if err := os.Mkdir(project, 0700); err != nil {
					t.Fatal(err)
				}
				switch kind {
				case "repository":
					runGit(project, "init", "-q")
				case "separate_git_dir":
					runGit(project, "init", "-q", "--separate-git-dir", filepath.Join(t.TempDir(), "gitdir"))
				case "fake_git_file":
					if err := os.WriteFile(filepath.Join(project, ".git"), []byte("not a Git directory\n"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := os.WriteFile(filepath.Join(project, ".gitignore"), []byte("local.dat\n"), 0600); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"keep.txt", "local.dat", "normal.bin"} {
				full := filepath.Join(project, name)
				if err := os.WriteFile(full, []byte("payload"), 0600); err != nil {
					t.Fatal(err)
				}
				want := name == "local.dat" || (name == "keep.txt" && (kind == "ordinary" || kind == "fake_git_file"))
				if kind != "fake_git_file" {
					err := exec.Command(git, "-C", project, "check-ignore", "-q", "--no-index", "--", name).Run()
					if err != nil {
						if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 1 {
							t.Fatal(err)
						}
					}
					if (err == nil) != want {
						t.Fatalf("Git control disagreed for %s: %v", name, err)
					}
				}
				got, err := collectGitIgnoredPaths(context.Background(), []string{full})
				if err != nil {
					t.Fatal(err)
				}
				if got[full] != want {
					t.Errorf("incorrect ignore boundary for %s: got %v want %v", name, got[full], want)
				}
			}
		})
	}
}
