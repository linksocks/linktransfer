package croc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestGitIgnoreMatchesGit(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git executable not available for differential testing")
	}
	for _, scenario := range []struct {
		pattern string
		names   []string
	}{
		{"/root.txt\n", []string{"root.txt", "sub/root.txt"}},
		{"space\\ \n", []string{"space ", "space", "sub/space "}},
		{"foo\\#bar\n", []string{"foo#bar", "foo\\#bar"}},
		{"\\!literal\n\\#literal\n", []string{"!literal", "#literal", "literal", "sub/!literal"}},
		{"[!a].txt\n", []string{"a.txt", "b.txt", "!.txt", "sub/b.txt"}},
		{"[[:digit:]].txt\n", []string{"1.txt", "a.txt", "sub/2.txt", "１.txt"}},
		{"a/**/b\n", []string{"a/b", "a/x/b", "a/x/y/b", "sub/a/b"}},
		{"a/**/b/c\n", []string{"a/b/c", "a/b/b/c", "a/x/b/c"}},
		{"a/**\n!a/b\n", []string{"a/b", "a/c", "a/d/b"}},
		{"foo/\n!foo/keep.txt\n", []string{"foo/keep.txt", "foo/bar", "sub/foo/keep.txt"}},
		{"dir/*\n!dir/sub/\n", []string{"dir/a", "dir/sub/a", "dir/sub/sub/a"}},
		{"foo   \n", []string{"foo", "foo ", "foo   "}},
		{"abc\\*\n", []string{"abc*", "abc1", "abc", "sub/abc*"}},
		{"?.txt\n", []string{"a.txt", "é.txt", "中.txt"}},
		{"[a-cx-z].txt\n", []string{"a.txt", "b.txt", "x.txt", "d.txt"}},
		{"[]a].txt\n", []string{"] .txt", "].txt", "a.txt", "b.txt"}},
		{"invalid[\n", []string{"invalid[", "invalid"}},
	} {
		t.Run(fmt.Sprintf("%q", scenario.pattern), func(t *testing.T) {
			root := t.TempDir()
			emptyConfig := filepath.Join(t.TempDir(), "empty")
			if err := os.WriteFile(emptyConfig, nil, 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("GIT_CONFIG_GLOBAL", emptyConfig)
			if out, err := exec.Command(git, "-C", root, "init", "-q").CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
			if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(scenario.pattern), 0600); err != nil {
				t.Fatal(err)
			}
			for _, name := range scenario.names {
				full := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte("payload"), 0600); err != nil {
					if runtime.GOOS == "windows" {
						continue
					}
					t.Fatal(err)
				}
				cmd := exec.Command(git, "-C", root, "-c", "core.ignorecase=false", "-c", "core.excludesFile="+emptyConfig, "check-ignore", "-q", "--no-index", "--", name)
				err := cmd.Run()
				want := err == nil
				if err != nil {
					if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 1 {
						t.Fatal(err)
					}
				}
				got, err := collectGitIgnoredPaths(context.Background(), []string{full})
				if err != nil {
					t.Fatal(err)
				}
				if got[full] != want {
					t.Errorf("path=%q pattern=%q Git=%v linktransfer=%v", name, scenario.pattern, want, got[full])
				}
			}
		})
	}
}
