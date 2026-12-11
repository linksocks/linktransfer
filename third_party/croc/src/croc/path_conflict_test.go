package croc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
)

func forceCaseInsensitive(_ *os.Root, _ string) (bool, error) {
	return false, nil
}

func TestDestinationLeaseBlocksCaseInsensitiveConcurrentPath(t *testing.T) {
	t.Chdir(t.TempDir())
	first := &destinationLease{caseProbe: forceCaseInsensitive}
	second := &destinationLease{caseProbe: forceCaseInsensitive}
	if err := first.reserve(context.Background(), []string{"Readme.txt"}, nil); err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	err := second.reserve(context.Background(), []string{"README.TXT"}, nil)
	if err == nil || !strings.Contains(err.Error(), "another transfer") {
		t.Fatalf("case-equivalent concurrent reservation error = %v", err)
	}
}

func withPromptIO(t *testing.T, input string, run func(stderr *os.File)) string {
	t.Helper()
	inputFile, err := os.CreateTemp(t.TempDir(), "stdin-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inputFile.WriteString(input); err != nil {
		t.Fatal(err)
	}
	if _, err := inputFile.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	stderrFile, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	oldStdin, oldStderr := os.Stdin, os.Stderr
	os.Stdin, os.Stderr = inputFile, stderrFile
	defer func() {
		os.Stdin, os.Stderr = oldStdin, oldStderr
		inputFile.Close()
		stderrFile.Close()
	}()
	run(stderrFile)
	if _, err := stderrFile.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if _, err := output.ReadFrom(stderrFile); err != nil {
		t.Fatal(err)
	}
	return output.String()
}

func newCaseConflictPair(t *testing.T, controlPort string, overwrite bool) (*Client, *Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	startPrivateRelay(t, controlPort, fmt.Sprint(atoiPort(controlPort)+1))
	sender, receiver := newOverwriteGuardPair(t, ctx, controlPort, overwrite)
	receiver.caseProbe = forceCaseInsensitive
	return sender, receiver
}

func atoiPort(value string) int {
	var port int
	fmt.Sscan(value, &port)
	return port
}

func requireCaseSensitiveDirectory(t *testing.T, path string) {
	t.Helper()
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	sensitive, probeErr := utils.NewPathCaseResolver(root).IsCaseSensitive(".")
	closeErr := root.Close()
	if err := errors.Join(probeErr, closeErr); err != nil {
		t.Fatal(err)
	}
	if !sensitive {
		t.Skip("test source requires a case-sensitive filesystem")
	}
}

func makeCaseConflictSource(t *testing.T) string {
	t.Helper()
	source := t.TempDir()
	requireCaseSensitiveDirectory(t, source)
	if err := os.WriteFile(filepath.Join(source, "Readme.txt"), []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "README.TXT"), []byte("later"), 0600); err != nil {
		t.Fatal(err)
	}
	return source
}

func caseConflictContent(file FileInfo) string {
	switch file.Name {
	case "Readme.txt":
		return "first"
	case "README.TXT":
		return "later"
	default:
		return ""
	}
}

func TestCrocCaseInsensitiveConflictOverwriteKeepsLaterFile(t *testing.T) {
	sender, receiver := newCaseConflictPair(t, "8651", true)
	source := makeCaseConflictSource(t)
	t.Chdir(t.TempDir())
	files, _, _, err := GetFilesInfo([]string{source}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	if sendErr != nil || recvErr != nil {
		t.Fatalf("transfer failed: sender=%v receiver=%v", sendErr, recvErr)
	}
	later := files[len(files)-1]
	earlier := files[0]
	laterPath := filepath.Join(later.FolderRemote, later.Name)
	earlierPath := filepath.Join(earlier.FolderRemote, earlier.Name)
	data, err := os.ReadFile(laterPath)
	if err != nil || string(data) != caseConflictContent(later) {
		t.Fatalf("later manifest entry was not retained: %q (%v)", data, err)
	}
	if _, err := os.Stat(earlierPath); !os.IsNotExist(err) {
		t.Fatalf("earlier conflicting file was also written: %v", err)
	}
}

func TestCrocCaseInsensitiveConflictHasDedicatedPrompt(t *testing.T) {
	sender, receiver := newCaseConflictPair(t, "8653", false)
	source := makeCaseConflictSource(t)
	t.Chdir(t.TempDir())
	files, _, _, err := GetFilesInfo([]string{source}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	output := withPromptIO(t, "2\n", func(_ *os.File) {
		sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
		if sendErr != nil || recvErr != nil {
			t.Fatalf("transfer failed: sender=%v receiver=%v", sendErr, recvErr)
		}
	})
	if !strings.Contains(strings.ToLower(output), "path conflicts") {
		t.Fatalf("dedicated path conflict prompt missing: %q", output)
	}
	if strings.Contains(output, "Overwrite '") {
		t.Fatalf("path conflict was presented as a normal overwrite prompt: %q", output)
	}
	if !strings.Contains(output, "2/2") {
		t.Fatalf("skipped conflict was not counted as completed: %q", output)
	}
	later := files[len(files)-1]
	laterPath := filepath.Join(later.FolderRemote, later.Name)
	data, err := os.ReadFile(laterPath)
	if err != nil || string(data) != caseConflictContent(later) {
		t.Fatalf("selected later file was not retained: %q (%v)", data, err)
	}
}

func TestCrocCaseInsensitiveParentDirectoryMapsBothFilesToOneDirectory(t *testing.T) {
	sender, receiver := newCaseConflictPair(t, "8669", false)
	source := t.TempDir()
	requireCaseSensitiveDirectory(t, source)
	if err := os.Mkdir(filepath.Join(source, "Project"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(source, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		filepath.Join("Project", "a.txt"): "first",
		filepath.Join("project", "b.txt"): "second",
	} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(t.TempDir())
	files, _, _, err := GetFilesInfo([]string{source}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	if sendErr != nil || recvErr != nil {
		t.Fatalf("transfer failed: sender=%v receiver=%v", sendErr, recvErr)
	}
	firstDir := filepath.Dir(filepath.Join(files[0].FolderRemote, files[0].Name))
	secondDir := filepath.Dir(filepath.Join(files[1].FolderRemote, files[1].Name))
	for name, want := range map[string]string{"a.txt": "first", "b.txt": "second"} {
		data, err := os.ReadFile(filepath.Join(firstDir, name))
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v; want %q", name, data, err, want)
		}
	}
	if firstDir != secondDir {
		if _, err := os.Stat(secondDir); !os.IsNotExist(err) {
			t.Fatalf("case-equivalent directory was not mapped to the first directory spelling: %v", err)
		}
	}
	if len(files) != 2 {
		t.Fatalf("transferred %d files, want 2", len(files))
	}
}
func TestCrocCaseInsensitiveEmptyDirectoriesAreDeduplicated(t *testing.T) {
	sender, receiver := newCaseConflictPair(t, "8673", false)
	source := t.TempDir()
	requireCaseSensitiveDirectory(t, source)
	if err := os.Mkdir(filepath.Join(source, "Project"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(source, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	if sendErr != nil || recvErr != nil {
		t.Fatalf("transfer failed: sender=%v receiver=%v", sendErr, recvErr)
	}
	if info, err := os.Stat(filepath.Join("001", "Project")); err != nil || !info.IsDir() {
		t.Fatalf("mapped empty directory was not created: %v", err)
	}
	if _, err := os.Stat(filepath.Join("001", "project")); !os.IsNotExist(err) {
		t.Fatalf("case-equivalent empty directory was created twice: %v", err)
	}
}

func TestCrocCaseInsensitiveParentDirectoryConflictKeepsLaterFile(t *testing.T) {
	sender, receiver := newCaseConflictPair(t, "8667", true)
	source := t.TempDir()
	requireCaseSensitiveDirectory(t, source)
	if err := os.Mkdir(filepath.Join(source, "Project"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(source, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "Project", "Readme.txt"), []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "project", "README.TXT"), []byte("later"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	files, _, _, err := GetFilesInfo([]string{source}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	if sendErr != nil || recvErr != nil {
		t.Fatalf("transfer failed: sender=%v receiver=%v", sendErr, recvErr)
	}
	later := files[len(files)-1]
	laterPath := filepath.Join(later.FolderRemote, later.Name)
	data, err := os.ReadFile(laterPath)
	if err != nil || string(data) != caseConflictContent(later) {
		t.Fatalf("later path under case-equivalent parent was not retained: %q (%v)", data, err)
	}
	if _, err := os.Stat(filepath.Join(files[0].FolderRemote, files[0].Name)); !os.IsNotExist(err) {
		t.Fatalf("earlier case-equivalent parent file was also written: %v", err)
	}
}

func TestCrocCaseInsensitiveConflictCanKeepFirstFile(t *testing.T) {
	sender, receiver := newCaseConflictPair(t, "8659", false)
	source := makeCaseConflictSource(t)
	t.Chdir(t.TempDir())
	files, _, _, err := GetFilesInfo([]string{source}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	withPromptIO(t, "1\n", func(_ *os.File) {
		sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
		if sendErr != nil || recvErr != nil {
			t.Fatalf("transfer failed: sender=%v receiver=%v", sendErr, recvErr)
		}
	})
	first := files[0]
	later := files[len(files)-1]
	firstPath := filepath.Join(first.FolderRemote, first.Name)
	laterPath := filepath.Join(later.FolderRemote, later.Name)
	data, err := os.ReadFile(firstPath)
	if err != nil || string(data) != caseConflictContent(first) {
		t.Fatalf("first file was not retained: %q (%v)", data, err)
	}
	if _, err := os.Stat(laterPath); !os.IsNotExist(err) {
		t.Fatalf("later conflicting file was also written: %v", err)
	}
}

func TestCrocCaseInsensitiveConflictCanCancelTransfer(t *testing.T) {
	sender, receiver := newCaseConflictPair(t, "8665", false)
	source := makeCaseConflictSource(t)
	t.Chdir(t.TempDir())
	files, _, _, err := GetFilesInfo([]string{source}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	withPromptIO(t, "c\n", func(_ *os.File) {
		sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
		if sendErr == nil && recvErr == nil {
			t.Fatal("cancelled path conflict was accepted")
		}
	})
	for _, file := range files {
		name := filepath.Join(file.FolderRemote, file.Name)
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("cancelled transfer wrote %s: %v", name, err)
		}
	}
}

func TestCrocCaseInsensitiveConflictCanRenameLaterFile(t *testing.T) {
	sender, receiver := newCaseConflictPair(t, "8655", false)
	source := makeCaseConflictSource(t)
	t.Chdir(t.TempDir())
	files, _, _, err := GetFilesInfo([]string{source}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	output := withPromptIO(t, "r\nREADME-copy.txt\n", func(_ *os.File) {
		sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
		if sendErr != nil || recvErr != nil {
			t.Fatalf("transfer failed: sender=%v receiver=%v", sendErr, recvErr)
		}
	})
	if !strings.Contains(strings.ToLower(output), "path conflicts") {
		t.Fatalf("rename was not offered in the path conflict prompt: %q", output)
	}
	first := files[0]
	later := files[len(files)-1]
	for name, want := range map[string]string{
		filepath.Join(first.FolderRemote, first.Name):        caseConflictContent(first),
		filepath.Join(later.FolderRemote, "README-copy.txt"): caseConflictContent(later),
	} {
		data, err := os.ReadFile(name)
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v; want %q", name, data, err, want)
		}
	}
}

func TestCrocCaseSensitiveTargetKeepsBothCaseVariants(t *testing.T) {
	startPrivateRelay(t, "8657", "8658")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sender, receiver := newOverwriteGuardPair(t, ctx, "8657", false)
	source := makeCaseConflictSource(t)
	target := t.TempDir()
	t.Chdir(target)
	root, err := os.OpenRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	sensitive, err := utils.NewPathCaseResolver(root).IsCaseSensitive(".")
	root.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !sensitive {
		t.Skip("test filesystem is case-insensitive")
	}
	files, _, _, err := GetFilesInfo([]string{source}, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	if sendErr != nil || recvErr != nil {
		t.Fatalf("transfer failed: sender=%v receiver=%v", sendErr, recvErr)
	}
	for _, file := range files {
		name := filepath.Join(file.FolderRemote, file.Name)
		data, err := os.ReadFile(name)
		if err != nil || string(data) != caseConflictContent(file) {
			t.Fatalf("%s = %q, %v; want %q", name, data, err, caseConflictContent(file))
		}
	}
}

func TestDestinationLeaseReusesCaseEquivalentParentAcrossReserveCalls(t *testing.T) {
	t.Chdir(t.TempDir())
	lease := &destinationLease{caseProbe: forceCaseInsensitive}
	t.Cleanup(func() {
		if err := lease.Close(); err != nil {
			t.Error(err)
		}
	})

	if err := lease.reserve(context.Background(), []string{filepath.Join("001", "Project", "one.txt")}, nil); err != nil {
		t.Fatal(err)
	}
	if err := lease.reserve(context.Background(), []string{filepath.Join("001", "project", "two.txt")}, nil); err != nil {
		t.Fatal(err)
	}
	if len(lease.directories) != 3 {
		t.Fatalf("case-equivalent parent directories created separate leases: %v", lease.directories)
	}
	firstDir, err := os.Stat(filepath.Join("001", "Project"))
	if err != nil {
		t.Fatal(err)
	}
	secondDir, secondErr := os.Stat(filepath.Join("001", "project"))
	if secondErr == nil && !os.SameFile(firstDir, secondDir) {
		t.Fatal("case-equivalent parent paths resolved to different directories")
	}
	if secondErr != nil && !os.IsNotExist(secondErr) {
		t.Fatal(secondErr)
	}
	group := lease.directories[filepath.Join("001", "PROJECT")]
	if group == nil {
		t.Fatal("case-equivalent parent lease is missing")
	}
	_, hasFirst := group.paths["ONE.TXT"]
	_, hasSecond := group.paths["TWO.TXT"]
	if !hasFirst || !hasSecond {
		t.Fatalf("reservation does not contain both paths: %+v", group)
	}
}
func TestCaseConflictUsesSameCanonicalPathForReservation(t *testing.T) {
	root := t.TempDir()
	osRoot, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer osRoot.Close()
	resolver := utils.NewPathCaseResolverWithProbe(osRoot, forceCaseInsensitive)
	first, err := resolver.Canonicalize(filepath.Join("Project", "Readme.txt"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := resolver.Canonicalize(filepath.Join("project", "README.TXT"))
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("case-equivalent paths have different reservation keys: %q != %q", first, second)
	}
}
