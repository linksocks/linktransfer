package linktransfer

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestCurrentBinaryConcurrentReceivers(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	wsURL := startLocalWSRelay(t)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	type result struct {
		index int
		role  string
		log   []byte
		err   error
	}
	type pair struct {
		send, recv *exec.Cmd
		dest, code string
		payload    []byte
	}
	pairs := make([]pair, 2)
	done := make(chan result, 2*len(pairs))
	for i := range pairs {
		code := newE2ECode()
		for i > 0 && relayBasePortFromCode(code, defaultThreads) == relayBasePortFromCode(pairs[0].code, defaultThreads) {
			code = newE2ECode()
		}
		source := filepath.Join(t.TempDir(), "data")
		payload := []byte(fmt.Sprintf("payload-%d", i))
		if err := os.WriteFile(source, payload, 0600); err != nil {
			t.Fatal(err)
		}
		out := t.TempDir()
		common := []string{"--code", code, "--url", wsURL, "--direct-mode", "relay-only"}
		send := exec.CommandContext(ctx, binary, append(append([]string{"send"}, common...), source)...)
		recv := exec.CommandContext(ctx, binary, append(append([]string{"recv"}, common...), "--out", out)...)
		send.Dir, recv.Dir = t.TempDir(), t.TempDir()
		send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken)
		recv.Env = send.Env
		pairs[i] = pair{send, recv, filepath.Join(out, "data"), code, payload}
	}
	for i, p := range pairs {
		go func() { b, err := p.recv.CombinedOutput(); done <- result{i, "recv", b, err} }()
	}
	time.Sleep(2 * time.Second)
	for i, p := range pairs {
		go func() { b, err := p.send.CombinedOutput(); done <- result{i, "send", b, err} }()
	}
	for range 2 * len(pairs) {
		r := <-done
		if r.err != nil {
			t.Errorf("pair %d %s: %v; log=%s", r.index, r.role, r.err, r.log)
			cancel()
		}
		if bytes.Contains(r.log, []byte("WARNING: DATA RACE")) {
			t.Errorf("pair %d %s reported a race: %s", r.index, r.role, r.log)
		}
	}
	for i, p := range pairs {
		got, err := os.ReadFile(p.dest)
		if err != nil || !bytes.Equal(got, p.payload) {
			t.Errorf("pair %d payload mismatch: %v", i, err)
		}
	}
}

func TestCurrentBinaryCancellation(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	if runtime.GOOS == "windows" {
		t.Skip("sending os.Interrupt to another process requires Unix")
	}
	t.Run("waiting_receiver", func(t *testing.T) {
		wsURL := startLocalWSRelay(t)
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "recv", "--url", wsURL, "--code", newE2ECode(), "--direct-mode", "relay-only")
		var output bytes.Buffer
		cmd.Stdout, cmd.Stderr = &output, &output
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1500 * time.Millisecond)
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			cancel()
			_ = cmd.Wait()
			t.Fatal(err)
		}
		err := cmd.Wait()
		exit, ok := err.(*exec.ExitError)
		if ctx.Err() != nil || !ok || exit.ExitCode() != 130 || bytes.Contains(output.Bytes(), []byte("WARNING: DATA RACE")) {
			t.Fatalf("cancel result %v; log=%s", err, output.String())
		}
	})
	t.Run("stdout_transfer", func(t *testing.T) {
		for i := 0; i < 3; i++ {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				wsURL := startLocalWSRelay(t)
				source := filepath.Join(t.TempDir(), "data.bin")
				if err := os.WriteFile(source, bytes.Repeat([]byte("payload"), 1<<20), 0600); err != nil {
					t.Fatal(err)
				}
				out := t.TempDir()
				staging := t.TempDir()
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				common := []string{"--url", wsURL, "--code", newE2ECode(), "--direct-mode", "relay-only"}
				send := exec.CommandContext(ctx, binary, append(append([]string{"send"}, common...), "--throttleUpload", "64k", source)...)
				recv := exec.CommandContext(ctx, binary, append(append([]string{"recv"}, common...), "--stdout", "--out", out)...)
				send.Dir, recv.Dir = t.TempDir(), t.TempDir()
				send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken)
				recv.Env = append(append([]string{}, send.Env...), "TMPDIR="+staging, "TEMP="+staging, "TMP="+staging)
				var sendLog, recvLog bytes.Buffer
				send.Stdout, send.Stderr = &sendLog, &sendLog
				recv.Stdout, recv.Stderr = &recvLog, &recvLog
				if err := send.Start(); err != nil {
					t.Fatal(err)
				}
				sd := make(chan error, 1)
				go func() { sd <- send.Wait() }()
				time.Sleep(500 * time.Millisecond)
				if err := recv.Start(); err != nil {
					cancel()
					<-sd
					t.Fatal(err)
				}
				rd := make(chan error, 1)
				go func() { rd <- recv.Wait() }()
				found := false
				until := time.Now().Add(7 * time.Second)
				for time.Now().Before(until) {
					dirs, err := filepath.Glob(filepath.Join(staging, ".lt-stdout-*"))
					if err == nil && len(dirs) > 0 {
						found = true
						break
					}
					time.Sleep(25 * time.Millisecond)
				}
				if found {
					time.Sleep(300 * time.Millisecond)
					_ = recv.Process.Signal(os.Interrupt)
				}
				recvErr := <-rd
				cancel()
				<-sd
				if !found {
					t.Fatalf("receiver did not start staging: %v %s", recvErr, recvLog.String())
				}
				if exit, ok := recvErr.(*exec.ExitError); !ok || exit.ExitCode() != 130 {
					t.Errorf("cancel exit=%v log=%s", recvErr, recvLog.String())
				}
				if dirs, err := filepath.Glob(filepath.Join(staging, ".lt-stdout-*")); err != nil || len(dirs) > 0 {
					t.Errorf("temporary stdout directories left after cancellation: %v (%v)", dirs, err)
				}
				if bytes.Contains(recvLog.Bytes(), []byte("WARNING: DATA RACE")) || bytes.Contains(sendLog.Bytes(), []byte("WARNING: DATA RACE")) {
					t.Errorf("race during cancellation: sender=%s receiver=%s", sendLog.String(), recvLog.String())
				}
			})
		}
	})
}
