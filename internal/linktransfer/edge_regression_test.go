package linktransfer

import (
	"github.com/linksocks/linktransfer/third_party/croc/src/models"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAskRejectsMissingInput(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	src := filepath.Join(t.TempDir(), "input.txt")
	dst := t.TempDir()
	mustWriteFile(t, src, "payload")
	old := os.Stdin
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = input
	defer func() { os.Stdin = old; input.Close() }()
	res := runE2ETransfer(t, wsURL, newE2ECode(), []string{src}, []string{"--out", dst, "--ask"})
	if res.sendErr == nil || res.recvErr == nil || !strings.Contains(res.recvErr.Error(), "refus") {
		t.Fatalf("missing confirmation accepted: send=%v recv=%v", res.sendErr, res.recvErr)
	}
	if _, err := os.Stat(filepath.Join(dst, "input.txt")); !os.IsNotExist(err) {
		t.Fatalf("unconfirmed file exists: %v", err)
	}
}

func TestMultipleOverwriteAnswers(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	src, dst := t.TempDir(), t.TempDir()
	first, second := filepath.Join(src, "a.txt"), filepath.Join(src, "b.txt")
	mustWriteFile(t, first, "first new")
	mustWriteFile(t, second, "second new")
	mustWriteFile(t, filepath.Join(dst, "a.txt"), "first old")
	mustWriteFile(t, filepath.Join(dst, "b.txt"), "second old")
	old := os.Stdin
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wr.WriteString("n\ny\n"); err != nil {
		t.Fatal(err)
	}
	wr.Close()
	os.Stdin = rd
	defer func() { os.Stdin = old; rd.Close() }()
	res := runE2ETransfer(t, wsURL, newE2ECode(), []string{first, second}, []string{"--out", dst})
	a, e1 := os.ReadFile(filepath.Join(dst, "a.txt"))
	b, e2 := os.ReadFile(filepath.Join(dst, "b.txt"))
	if res.sendErr != nil || res.recvErr != nil || e1 != nil || e2 != nil || string(a) != "first old" || string(b) != "second new" {
		t.Fatalf("send=%v recv=%v first=%q second=%q read=%v %v", res.sendErr, res.recvErr, a, b, e1, e2)
	}
}

func TestResumeMultipleFilesInOneSession(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	src, dst := t.TempDir(), t.TempDir()
	chunk := models.TCP_BUFFER_SIZE / 2
	a := strings.Repeat("A", chunk) + strings.Repeat("B", chunk) + strings.Repeat("C", chunk)
	b := strings.Repeat("another payload\n", 10000)
	first, second := filepath.Join(src, "a.bin"), filepath.Join(src, "b.bin")
	mustWriteFile(t, first, a)
	mustWriteFile(t, second, b)
	mustWriteFile(t, filepath.Join(dst, "a.bin"), strings.Repeat("A", chunk)+strings.Repeat("X", chunk)+strings.Repeat("C", chunk))
	old := os.Stdin
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wr.WriteString("y\n"); err != nil {
		t.Fatal(err)
	}
	wr.Close()
	os.Stdin = rd
	defer func() { os.Stdin = old; rd.Close() }()
	res := runE2ETransfer(t, wsURL, newE2ECode(), []string{"--threads", "4", first, second}, []string{"--threads", "4", "--out", dst})
	gotA, e1 := os.ReadFile(filepath.Join(dst, "a.bin"))
	gotB, e2 := os.ReadFile(filepath.Join(dst, "b.bin"))
	if res.sendErr != nil || res.recvErr != nil || e1 != nil || e2 != nil || string(gotA) != a || string(gotB) != b {
		t.Fatalf("multi-file resume: send=%v recv=%v first=%v second=%v read=%v %v", res.sendErr, res.recvErr, string(gotA) == a, string(gotB) == b, e1, e2)
	}
}

func TestOrdinaryFileWithStdinPrefixRespectsOverwrite(t *testing.T) {
	wsURL := startLocalWSRelay(t)
	src := filepath.Join(t.TempDir(), "croc-stdin-note.txt")
	dst := t.TempDir()
	mustWriteFile(t, src, "replacement")
	target := filepath.Join(dst, filepath.Base(src))
	mustWriteFile(t, target, "original")
	old := os.Stdin
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = input
	defer func() { os.Stdin = old; input.Close() }()
	res := runE2ETransfer(t, wsURL, newE2ECode(), []string{src}, []string{"--out", dst})
	got, err := os.ReadFile(target)
	if res.sendErr != nil || res.recvErr != nil || err != nil || string(got) != "original" {
		t.Fatalf("send=%v recv=%v existing=%q read=%v", res.sendErr, res.recvErr, got, err)
	}
}
