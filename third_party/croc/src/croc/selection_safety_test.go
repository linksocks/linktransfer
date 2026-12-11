package croc

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCollectedPathsRejectReceiverInvalidNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires creation of Windows-incompatible names")
	}
	for _, name := range []string{"CON.txt", "bad:name.txt", "trailing.", "trailing ", ".ssh/child"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "project")
			file := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("payload"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := GetFilesInfoWithOutput([]string{dir}, false, false, nil, io.Discard); err == nil {
				t.Fatal("sender accepted a name rejected by the receiver")
			}
		})
	}
}
