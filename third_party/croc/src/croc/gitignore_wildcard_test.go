package croc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGetFilesInfoGitIgnoreWildcardPatterns(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	entries := map[string]string{
		".gitignore":           "sample?.log\nliteral+name.txt\ncache/**/secret.txt\n[ab].tmp\n",
		"sample1.log":          "exclude",
		"sample12.log":         "keep",
		"sample.log":           "keep",
		"literal+name.txt":     "exclude",
		"literalname.txt":      "keep",
		"cache/secret.txt":     "exclude",
		"cache/sub/secret.txt": "exclude",
		"cache/sub/keep.txt":   "keep",
		"a.tmp":                "exclude",
		"c.tmp":                "keep",
	}
	for name, content := range entries {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, _, _, err := GetFilesInfo([]string{root}, false, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range files {
		names[filepath.ToSlash(filepath.Join(f.FolderRemote, f.Name))] = true
	}
	for name, content := range entries {
		path := filepath.ToSlash(filepath.Join(filepath.Base(root), name))
		if content == "exclude" && names[path] || content == "keep" && !names[path] {
			t.Errorf("incorrect match for %s: selected=%v, expected=%s", name, names[path], content)
		}
	}
}
