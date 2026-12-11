package linktransfer

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCurrentBinarySourceManifestChanged(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, kind := range []string{"unchanged", "regular_missing", "regular_identical", "empty_grown", "symlink_replaced"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			ws := startLocalWSRelay(t)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			source := filepath.Join(t.TempDir(), "data")
			out := t.TempDir()
			target := filepath.Join(out, "data")
			switch kind {
			case "empty_grown":
				mustWriteFile(t, source, "")
			case "symlink_replaced":
				if err := os.Symlink("old-target", source); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			default:
				mustWriteFile(t, source, "old-data")
				if kind == "regular_identical" {
					mustWriteFile(t, target, "old-data")
				}
			}
			common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			s := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, common...), source), false)
			waitReconnectLog(t, s, "Ready to send", 1)
			r := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, common...), "--out", out, "--ask"), true)
			waitReconnectLog(t, r, "Accept from machine", 1)
			switch kind {
			case "regular_missing", "regular_identical", "empty_grown":
				mustWriteFile(t, source, "new-data-longer")
			case "symlink_replaced":
				if err := os.Remove(source); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("new-target-longer", source); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := fmt.Fprintln(r.input, "y"); err != nil {
				t.Fatal(err)
			}
			<-r.done
			<-s.done
			if kind == "unchanged" {
				src, e1 := os.ReadFile(source)
				dst, e2 := os.ReadFile(target)
				if s.err != nil || r.err != nil || e1 != nil || e2 != nil || !bytes.Equal(src, dst) {
					t.Fatalf("unchanged control failed: sender=%v receiver=%v read=%v/%v", s.err, r.err, e1, e2)
				}
			} else if s.err == nil || r.err == nil || !strings.Contains(s.log.String(), "source file") || !strings.Contains(r.log.String(), "source file") {
				t.Fatalf("changed manifest was accepted: sender=%v receiver=%v", s.err, r.err)
			}
		})
	}
}

func TestCurrentBinaryGitIgnoreSemantics(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, packed := range []bool{false, true} {
		t.Run(fmt.Sprint(packed), func(t *testing.T) {
			t.Parallel()
			ws := startLocalWSRelay(t)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			src := filepath.Join(t.TempDir(), "project")
			out := t.TempDir()
			mustWriteFile(t, filepath.Join(src, ".gitignore"), "[!a].txt\n[[:digit:]].log\ncache/**\n!cache/keep.dat\n")
			expected := map[string]bool{
				"a.txt": true, "b.txt": false, "sub/b.txt": false,
				"1.log": false, "x.log": true, "sub/2.log": false,
				"cache/keep.dat": true, "cache/drop.dat": false, "normal.dat": true,
			}
			for name, want := range expected {
				mustWriteFile(t, filepath.Join(src, filepath.FromSlash(name)), "payload:"+name)
				_ = want
			}
			if git, err := exec.LookPath("git"); err == nil {
				if output, err := exec.Command(git, "-C", src, "init", "-q").CombinedOutput(); err != nil {
					t.Fatal(err, string(output))
				}
				for name, want := range expected {
					err := exec.Command(git, "-C", src, "check-ignore", "--no-index", "-q", "--", name).Run()
					if err != nil {
						if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 1 {
							t.Fatal(err)
						}
					}
					if (err != nil) != want {
						t.Fatalf("Git control disagrees for %s", name)
					}
				}
			}
			common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			args := append(append([]string{"send"}, common...), "--git", "--exclude", ".git/", src)
			if packed {
				args = append(args, "--zip")
			}
			s := startReconnectProcess(t, ctx, binary, args, false)
			waitReconnectLog(t, s, "Ready to send", 1)
			r := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, common...), "--out", out), false)
			<-r.done
			<-s.done
			if s.err != nil || r.err != nil {
				t.Fatalf("transfer failure: %v %v", s.err, r.err)
			}
			for name, want := range expected {
				data, err := os.ReadFile(filepath.Join(out, "project", filepath.FromSlash(name)))
				if want {
					if err != nil || string(data) != "payload:"+name {
						t.Errorf("included file missing or altered: %s (%v)", name, err)
					}
				} else if !os.IsNotExist(err) {
					t.Errorf("ignored file received: %s (%v)", name, err)
				}
			}
		})
	}
}

func TestCurrentBinaryMixedDestinationConflict(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, conflicting := range []bool{false, true} {
		t.Run(fmt.Sprint(conflicting), func(t *testing.T) {
			t.Parallel()
			ws := startLocalWSRelay(t)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			root := t.TempDir()
			plain := filepath.Join(root, "data.txt")
			project := filepath.Join(root, "project")
			out := t.TempDir()
			mustWriteFile(t, plain, "first")
			mustWriteFile(t, filepath.Join(project, "a.txt"), "first zip entry")
			mustWriteFile(t, filepath.Join(project, "z.txt"), "new zip entry")
			mustWriteFile(t, filepath.Join(out, "project", "z.txt"), "old zip entry")
			commonA := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			sendA := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, commonA...), "--zip", plain, project), false)
			waitReconnectLog(t, sendA, "Ready to send", 1)
			recvA := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, commonA...), "--out", out), true)
			waitReconnectLog(t, recvA, "Overwrite 'project/z.txt'", 1)
			target := filepath.Join(out, "data.txt")
			if b, err := os.ReadFile(target); err != nil || string(b) != "first" {
				t.Fatalf("first payload not completed: %q %v", b, err)
			}
			name := "unrelated.txt"
			if conflicting {
				name = "data.txt"
			}
			other := filepath.Join(t.TempDir(), name)
			mustWriteFile(t, other, "second")
			commonB := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			sendB := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, commonB...), other), false)
			waitReconnectLog(t, sendB, "Ready to send", 1)
			recvB := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, commonB...), "--out", out, "--overwrite"), false)
			<-recvB.done
			<-sendB.done
			if conflicting {
				if recvB.err == nil || sendB.err == nil || !strings.Contains(recvB.log.String(), "another transfer") {
					t.Errorf("overlapping task was not rejected: sender=%v receiver=%v", sendB.err, recvB.err)
				}
			} else if recvB.err != nil || sendB.err != nil {
				t.Fatalf("disjoint concurrent task failed: %v %v", sendB.err, recvB.err)
			}
			if _, err := fmt.Fprintln(recvA.input, "y"); err != nil {
				t.Fatal(err)
			}
			<-recvA.done
			<-sendA.done
			data, err := os.ReadFile(target)
			z, e2 := os.ReadFile(filepath.Join(out, "project", "z.txt"))
			if sendA.err != nil || recvA.err != nil || err != nil || e2 != nil || string(data) != "first" || string(z) != "new zip entry" {
				t.Fatalf("first transfer was compromised: send=%v recv=%v plain=%q (%v) ZIP=%q (%v)", sendA.err, recvA.err, data, err, z, e2)
			}
			if conflicting {
				commonC := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
				sendC := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, commonC...), other), false)
				waitReconnectLog(t, sendC, "Ready to send", 1)
				recvC := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, commonC...), "--out", out, "--overwrite"), false)
				<-recvC.done
				<-sendC.done
				data, err := os.ReadFile(target)
				if recvC.err != nil || sendC.err != nil || err != nil || string(data) != "second" {
					t.Fatalf("reservation did not release: send=%v recv=%v data=%q (%v)", sendC.err, recvC.err, data, err)
				}
			}
		})
	}
}
