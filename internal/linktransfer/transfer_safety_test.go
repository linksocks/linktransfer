package linktransfer

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCurrentBinarySlowConfirmation(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, packed := range []bool{false, true} {
		t.Run(fmt.Sprint(packed), func(t *testing.T) {
			t.Parallel()
			ws := startLocalWSRelay(t)
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			source := filepath.Join(t.TempDir(), "project")
			out := t.TempDir()
			mustWriteFile(t, filepath.Join(source, "a.txt"), "first")
			mustWriteFile(t, filepath.Join(source, "z.txt"), "replacement")
			mustWriteFile(t, filepath.Join(out, "project", "z.txt"), "existing")
			common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			args := append(append([]string{"send"}, common...), source)
			prompt := "Resume 'project/z.txt'"
			if packed {
				args = append(args, "--zip")
				prompt = "Overwrite 'project/z.txt'"
			}
			send := startReconnectProcess(t, ctx, binary, args, false)
			waitReconnectLog(t, send, "Ready to send", 1)
			recv := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, common...), "--out", out), true)
			waitReconnectLog(t, recv, prompt, 1)
			time.Sleep(19 * time.Second)
			if strings.Contains(send.log.String(), "Waiting for a new receiver") || strings.Contains(recv.log.String(), "Sender is not available yet") || strings.Count(recv.log.String(), prompt) != 1 {
				t.Fatal("waiting for an answer unexpectedly restarted the transfer")
			}
			if _, err := fmt.Fprintln(recv.input, "y"); err != nil {
				t.Fatal(err)
			}
			<-recv.done
			<-send.done
			data, err := os.ReadFile(filepath.Join(out, "project", "z.txt"))
			if send.err != nil || recv.err != nil || err != nil || string(data) != "replacement" {
				t.Fatalf("transfer failed: sender=%v receiver=%v payload=%q err=%v", send.err, recv.err, data, err)
			}
		})
	}
}

func TestCurrentBinaryResumeAuthorization(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("requires a compiled client and Unix signals")
	}
	for _, replaced := range []bool{false, true} {
		t.Run(fmt.Sprint(replaced), func(t *testing.T) {
			t.Parallel()
			ws := startLocalWSRelay(t)
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			source := filepath.Join(t.TempDir(), "data.bin")
			payload := strings.Repeat("A", 1<<20)
			unrelated := strings.Repeat("B", len(payload))
			mustWriteFile(t, source, payload)
			out := t.TempDir()
			target := filepath.Join(out, "data.bin")
			common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only", "--threads", "1"}
			sendArgs := append(append([]string{"send"}, common...), source)
			recvArgs := append(append([]string{"recv"}, common...), "--out", out)
			send := startReconnectProcess(t, ctx, binary, append(append([]string{}, sendArgs...), "--throttleUpload", "64k"), false)
			waitReconnectLog(t, send, "Ready to send", 1)
			recv := startReconnectProcess(t, ctx, binary, recvArgs, true)
			deadline := time.Now().Add(10 * time.Second)
			for {
				data, err := os.ReadFile(target)
				if err == nil && len(data) == len(payload) && data[0] == 'A' && data[len(data)-1] == 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("partial file not observed")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := send.cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			<-send.done
			waitReconnectLog(t, recv, "Sender left the transfer.", 1)
			if replaced {
				old, err := os.Stat(target)
				if err != nil {
					t.Fatal(err)
				}
				replacement := filepath.Join(out, "replacement")
				mustWriteFile(t, replacement, unrelated)
				if err := os.Rename(replacement, target); err != nil {
					t.Fatal(err)
				}
				now, err := os.Stat(target)
				if err != nil || os.SameFile(old, now) {
					t.Fatal("replacement did not change file identity")
				}
			}
			next := startReconnectProcess(t, ctx, binary, sendArgs, false)
			if replaced {
				waitReconnectLog(t, recv, "Resume '", 1)
				if _, err := fmt.Fprintln(recv.input, "n"); err != nil {
					t.Fatal(err)
				}
			}
			<-recv.done
			<-next.done
			data, err := os.ReadFile(target)
			want := payload
			if replaced {
				want = unrelated
			}
			if next.err != nil || recv.err != nil || err != nil || string(data) != want {
				t.Fatalf("sender=%v receiver=%v correct payload=%v read=%v", next.err, recv.err, string(data) == want, err)
			}
		})
	}
}

func TestCurrentBinaryBlockedStdout(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" || runtime.GOOS == "windows" {
		t.Skip("requires a compiled client and Unix signals")
	}
	ws := startLocalWSRelay(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	source := filepath.Join(t.TempDir(), "data.bin")
	mustWriteFile(t, source, strings.Repeat("ABCD", 256<<10))
	out := t.TempDir()
	temp := t.TempDir()
	common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
	send := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, common...), source), false)
	waitReconnectLog(t, send, "Ready to send", 1)
	recv := exec.CommandContext(ctx, binary, append(append([]string{"recv"}, common...), "--out", out, "--stdout")...)
	recv.Dir = t.TempDir()
	recv.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken, "TMPDIR="+temp, "TEMP="+temp, "TMP="+temp)
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	recv.Stdout = write
	log := &reconnectLog{}
	recv.Stderr = log
	if err := recv.Start(); err != nil {
		write.Close()
		t.Fatal(err)
	}
	write.Close()
	defer recv.Process.Kill()
	done := make(chan error, 1)
	go func() { done <- recv.Wait() }()
	first := make(chan error, 1)
	go func() {
		var b [1]byte
		_, err := io.ReadFull(read, b[:])
		first <- err
	}()
	select {
	case err := <-first:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no stdout payload")
	}
	time.Sleep(100 * time.Millisecond)
	if err := recv.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 130 {
			t.Fatalf("cancel result=%v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("stdout cancellation did not exit")
	}
	for _, dir := range []string{out, temp} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Errorf("temporary payloads left in %s: %v (%v)", dir, entries, err)
		}
	}
}

func TestCurrentBinaryReadonlyDirectory(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" || runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires a compiled client and an unprivileged Unix user")
	}
	for _, kind := range []string{"text", "zip", "stdout"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			ws := startLocalWSRelay(t)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			source := filepath.Join(t.TempDir(), "project")
			mustWriteFile(t, filepath.Join(source, "data.txt"), "payload")
			ro := t.TempDir()
			if err := os.Chmod(ro, 0555); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(ro, 0700)
			temp := t.TempDir()
			out := t.TempDir()
			common := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			sendArgs := append(append([]string{"send"}, common...), filepath.Join(source, "data.txt"))
			recvArgs := append([]string{"recv"}, common...)
			switch kind {
			case "text":
				sendArgs = append(append([]string{"send"}, common...), "--text", "payload")
			case "zip":
				sendArgs = append(append([]string{"send"}, common...), "--zip", source)
				recvArgs = append(recvArgs, "--out", out)
			case "stdout":
				recvArgs = append(recvArgs, "--stdout")
			}
			send := exec.CommandContext(ctx, binary, sendArgs...)
			recv := exec.CommandContext(ctx, binary, recvArgs...)
			send.Dir, recv.Dir = ro, ro
			send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken, "TMPDIR="+temp, "TEMP="+temp, "TMP="+temp)
			recv.Env = send.Env
			slog, rlog := &reconnectLog{}, &reconnectLog{}
			var output bytes.Buffer
			send.Stderr, recv.Stderr, recv.Stdout = slog, rlog, &output
			if err := send.Start(); err != nil {
				t.Fatal(err)
			}
			sdone := make(chan error, 1)
			go func() { sdone <- send.Wait() }()
			defer send.Process.Kill()
			time.Sleep(400 * time.Millisecond)
			select {
			case err := <-sdone:
				t.Fatalf("send exited before receiver: %v %s", err, slog.String())
			default:
			}
			recvErr := recv.Run()
			sendErr := <-sdone
			if sendErr != nil || recvErr != nil {
				t.Fatalf("send=%v recv=%v sender=%s receiver=%s", sendErr, recvErr, slog.String(), rlog.String())
			}
			if kind == "zip" {
				data, err := os.ReadFile(filepath.Join(out, "project", "data.txt"))
				if err != nil || string(data) != "payload" {
					t.Fatalf("archive output=%q (%v)", data, err)
				}
			} else if output.String() != "payload" {
				t.Fatalf("stdout=%q", output.String())
			}
			entries, err := os.ReadDir(temp)
			if err != nil || len(entries) != 0 {
				t.Fatalf("temporary files remain: %v (%v)", entries, err)
			}
		})
	}
}

func TestCurrentBinaryConcurrentCompletedFile(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	ws := startLocalWSRelay(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	first := filepath.Join(t.TempDir(), "project")
	second := filepath.Join(t.TempDir(), "project")
	out := t.TempDir()
	mustWriteFile(t, filepath.Join(first, "a.txt"), "first")
	mustWriteFile(t, filepath.Join(first, "z.txt"), "new")
	mustWriteFile(t, filepath.Join(second, "a.txt"), "second")
	mustWriteFile(t, filepath.Join(out, "project", "z.txt"), "old")
	commonA := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
	commonB := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
	sendA := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, commonA...), first), false)
	waitReconnectLog(t, sendA, "Ready to send", 1)
	recvA := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, commonA...), "--out", out), true)
	waitReconnectLog(t, recvA, "Resume '", 1)
	target := filepath.Join(out, "project", "a.txt")
	if data, err := os.ReadFile(target); err != nil || string(data) != "first" {
		t.Fatalf("first transfer checkpoint: %q (%v)", data, err)
	}
	sendB := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, commonB...), second), false)
	waitReconnectLog(t, sendB, "Ready to send", 1)
	recvB := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, commonB...), "--out", out, "--overwrite"), false)
	<-recvB.done
	<-sendB.done
	if sendB.err == nil || recvB.err == nil || !strings.Contains(recvB.log.String(), "another transfer") {
		t.Errorf("overlapping overwrite was not rejected: sender=%v receiver=%v", sendB.err, recvB.err)
	}
	if _, err := fmt.Fprintln(recvA.input, "y"); err != nil {
		t.Fatal(err)
	}
	<-recvA.done
	<-sendA.done
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "first" || recvA.err != nil || sendA.err != nil {
		t.Fatalf("first transfer was compromised: sender=%v receiver=%v data=%q err=%v", sendA.err, recvA.err, data, err)
	}
}
