package croc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateSourcePathRejectsReplacedParentDirectory(t *testing.T) {
	base := t.TempDir()
	parent := filepath.Join(base, "source")
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "payload.txt"), []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "payload.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	parentInfo, err := os.Stat(parent)
	if err != nil {
		t.Fatal(err)
	}
	fileInfo, err := os.Lstat(filepath.Join(parent, "payload.txt"))
	if err != nil {
		t.Fatal(err)
	}
	selected := FileInfo{
		Name:             fileInfo.Name(),
		FolderSource:     parent,
		Size:             fileInfo.Size(),
		ModTime:          fileInfo.ModTime(),
		Mode:             fileInfo.Mode(),
		sourceInfo:       fileInfo,
		sourceParentInfo: parentInfo,
	}
	saved := filepath.Join(base, "saved-source")
	if err := os.Rename(parent, saved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, parent); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := validateSourcePath(filepath.Join(parent, selected.Name), selected); err == nil {
		t.Fatal("validateSourcePath accepted a source parent replaced by a symlink")
	}
}
