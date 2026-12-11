package linktransfer

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCurrentBinaryInvalidUTF8(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" || runtime.GOOS != "linux" {
		t.Skip("requires a compiled client and byte-oriented Unix filenames")
	}
	invalid := "bad-" + string([]byte{0xff})
	for _, kind := range []string{"file", "directory", "empty_directory", "symlink_target", "unicode", "zip_entry", "zip_root"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			root := filepath.Join(t.TempDir(), "project")
			name := "café-�.txt"
			folder := ""
			if kind == "zip_root" {
				root = filepath.Join(filepath.Dir(root), invalid)
			}
			switch kind {
			case "file", "zip_entry":
				name = invalid + ".txt"
			case "directory", "empty_directory":
				folder = invalid
			}
			path := filepath.Join(root, folder, name)
			switch kind {
			case "empty_directory":
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
			case "symlink_target":
				if err := os.MkdirAll(root, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(invalid, path); err != nil {
					t.Fatal(err)
				}
			default:
				mustWriteFile(t, path, "payload")
			}
			ws := startLocalWSRelay(t)
			common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			args := append(append([]string{"send"}, common...), root)
			valid := kind == "unicode" || kind == "zip_entry" || kind == "zip_root"
			if strings.HasPrefix(kind, "zip_") {
				args = append(args, "--zip")
			}
			s := startReconnectProcess(t, ctx, binary, args, false)
			if !valid {
				select {
				case <-s.done:
					exit, ok := s.err.(*exec.ExitError)
					if !ok || exit.ExitCode() != 1 || !strings.Contains(s.log.String(), "UTF-8") || strings.Contains(s.log.String(), "Connecting to") {
						t.Fatalf("invalid path must be rejected before connecting: %v %s", s.err, s.log.String())
					}
				case <-time.After(3 * time.Second):
					t.Fatal("invalid path was not rejected during selection")
				}
				return
			}
			waitReconnectLog(t, s, "Ready to send", 1)
			out := t.TempDir()
			r := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, common...), "--out", out), false)
			<-r.done
			<-s.done
			data, err := os.ReadFile(filepath.Join(out, filepath.Base(root), folder, name))
			if s.err != nil || r.err != nil || err != nil || string(data) != "payload" {
				t.Fatalf("valid path not preserved: send=%v recv=%v payload=%q err=%v", s.err, r.err, data, err)
			}
		})
	}
}

func TestCurrentBinaryStdoutReconnect(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("requires a compiled client and Unix signals")
	}
	for _, started := range []bool{false, true} {
		t.Run(map[bool]string{false: "before_output", true: "during_output"}[started], func(t *testing.T) {
			t.Parallel()
			ws := startLocalWSRelay(t)
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			payload := strings.Repeat("ABCD", 256<<10)
			source := filepath.Join(t.TempDir(), "data.bin")
			mustWriteFile(t, source, payload)
			out := t.TempDir()
			temp := t.TempDir()
			common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only", "--threads", "1"}
			args := append(append([]string{"send"}, common...), source)
			initial := append([]string{}, args...)
			if !started {
				initial = append(initial, "--throttleUpload", "64k")
			}
			send := startReconnectProcess(t, ctx, binary, initial, false)
			waitReconnectLog(t, send, "Ready to send", 1)
			recv := exec.CommandContext(ctx, binary, append(append([]string{"recv"}, common...), "--out", out, "--stdout")...)
			recv.Dir = t.TempDir()
			recv.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken, "TMPDIR="+temp, "TEMP="+temp, "TMP="+temp)
			read, write, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer read.Close()
			log := &reconnectLog{}
			recv.Stderr, recv.Stdout = log, write
			if err := recv.Start(); err != nil {
				write.Close()
				t.Fatal(err)
			}
			write.Close()
			defer recv.Process.Kill()
			done := make(chan error, 1)
			go func() { done <- recv.Wait() }()
			var first []byte
			if started {
				b := make([]byte, 1)
				ready := make(chan error, 1)
				go func() { _, e := io.ReadFull(read, b); ready <- e }()
				select {
				case e := <-ready:
					if e != nil {
						t.Fatal(e)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("no output")
				}
				first = b
			} else {
				deadline := time.Now().Add(10 * time.Second)
				for {
					paths, _ := filepath.Glob(filepath.Join(temp, ".lt-stdout-*", "*", "data.bin"))
					if len(paths) == 1 {
						data, err := os.ReadFile(paths[0])
						if err == nil && len(data) == len(payload) && data[0] == 'A' && data[len(data)-1] == 0 {
							break
						}
					}
					if time.Now().After(deadline) {
						t.Fatal("no partial staged payload")
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			if started {
				if err := read.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if err := send.cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			<-send.done
			deadline := time.NewTimer(12 * time.Second)
			defer deadline.Stop()
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case err := <-done:
					if !started {
						t.Fatalf("receiver failed before output: %v %s", err, log.String())
					}
					var data []byte
					var readErr error
					if started {
						data = append(data, first...)
					} else {
						data, readErr = io.ReadAll(read)
						data = append(first, data...)
					}
					if err == nil || readErr != nil || len(data) == 0 || len(data) >= len(payload) || !bytes.HasPrefix([]byte(payload), data) {
						t.Fatalf("interrupted output must fail without replay: exit=%v output=%d read=%v", err, len(data), readErr)
					}
					if !strings.Contains(log.String(), "stdout") || !strings.Contains(log.String(), "retry") {
						t.Fatalf("missing non-retryable stdout error: %s", log.String())
					}
					if entries, err := os.ReadDir(temp); err != nil || len(entries) != 0 {
						t.Fatalf("temporary payload remains: %v (%v)", entries, err)
					}
					return
				case <-deadline.C:
					t.Fatalf("no terminal or retry state: %s", log.String())
				case <-tick.C:
					if !strings.Contains(log.String(), "Sender left the transfer.") && !strings.Contains(log.String(), "Sender is not available yet") && !strings.Contains(log.String(), "Waiting for sender to reconnect") {
						continue
					}
					next := startReconnectProcess(t, ctx, binary, args, false)
					output := make(chan []byte, 1)
					go func() { data, _ := io.ReadAll(read); output <- append(first, data...) }()
					err := <-done
					<-next.done
					data := <-output
					if started {
						t.Fatalf("receiver restarted after output began: exit=%v sender=%v output=%d expected=%d", err, next.err, len(data), len(payload))
					}
					if err != nil || next.err != nil || string(data) != payload {
						t.Fatalf("pre-output retry failed: recv=%v send=%v exact=%v", err, next.err, string(data) == payload)
					}
					if entries, err := os.ReadDir(temp); err != nil || len(entries) != 0 {
						t.Fatalf("temporary payload remains: %v (%v)", entries, err)
					}
					return
				}
			}
		})
	}
}
