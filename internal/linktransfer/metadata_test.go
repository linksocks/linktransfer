package linktransfer

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPreservePermissionsReceiverOnly(t *testing.T) {
	recv := newRecvCmd(context.Background())
	flag := recv.Flags().Lookup("preserve-permissions")
	if flag == nil || flag.DefValue != "false" {
		t.Fatal("receiver must offer an opt-in preserve-permissions flag")
	}
	if newSendCmd(context.Background()).Flags().Lookup("preserve-permissions") != nil {
		t.Fatal("permission preservation must be controlled by the receiver")
	}
}

func TestCurrentBinaryFileMetadata(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits and umask are required")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("POSIX shell is not available")
	}
	for _, zipped := range []bool{false, true} {
		for _, preserve := range []bool{false, true} {
			t.Run(fmt.Sprintf("zip_%v_preserve_%v", zipped, preserve), func(t *testing.T) {
				wsURL := startLocalWSRelay(t)
				source := filepath.Join(t.TempDir(), "folder")
				if err := os.Mkdir(source, 0700); err != nil {
					t.Fatal(err)
				}
				wantTime := time.Unix(1600000000, 0)
				files := []struct {
					name    string
					payload string
					mode    os.FileMode
				}{
					{"readonly.txt", "payload", 0400},
					{"empty.sh", "", 0700},
				}
				for _, f := range files {
					path := filepath.Join(source, f.name)
					if err := os.WriteFile(path, []byte(f.payload), 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.Chmod(path, f.mode); err != nil {
						t.Fatal(err)
					}
					if err := os.Chtimes(path, wantTime, wantTime); err != nil {
						t.Fatal(err)
					}
				}
				output := t.TempDir()
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				common := []string{"--code", newE2ECode(), "--url", wsURL, "--direct-mode", "relay-only", "--quiet"}
				sendArgs := append([]string{"send"}, common...)
				if zipped {
					sendArgs = append(sendArgs, "--zip")
				}
				sendArgs = append(sendArgs, source)
				recvArgs := append(append([]string{"recv"}, common...), "--out", output)
				if preserve {
					recvArgs = append(recvArgs, "--preserve-permissions")
				}
				send := exec.CommandContext(ctx, binary, sendArgs...)
				recv := exec.CommandContext(ctx, sh, append([]string{"-c", "umask 027; exec \"$@\"", "sh", binary}, recvArgs...)...)
				send.Dir = t.TempDir()
				recv.Dir = t.TempDir()
				send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken)
				recv.Env = send.Env
				type result struct {
					log []byte
					err error
				}
				sd, rd := make(chan result, 1), make(chan result, 1)
				go func() { b, err := send.CombinedOutput(); sd <- result{b, err} }()
				time.Sleep(500 * time.Millisecond)
				go func() { b, err := recv.CombinedOutput(); rd <- result{b, err} }()
				sr, rr := <-sd, <-rd
				if sr.err != nil || rr.err != nil {
					t.Fatalf("send=%v recv=%v; sender=%s receiver=%s", sr.err, rr.err, sr.log, rr.log)
				}
				for _, f := range files {
					path := filepath.Join(output, "folder", f.name)
					data, err := os.ReadFile(path)
					if err != nil || string(data) != f.payload {
						t.Fatalf("received %s=%q err=%v", f.name, data, err)
					}
					info, err := os.Stat(path)
					if err != nil {
						t.Fatal(err)
					}
					wantMode := os.FileMode(0640)
					if preserve {
						wantMode = f.mode
					}
					if info.Mode().Perm() != wantMode || !info.ModTime().Equal(wantTime) {
						t.Errorf("%s mode=%o want=%o, mtime=%v want=%v", f.name, info.Mode().Perm(), wantMode, info.ModTime(), wantTime)
					}
				}
			})
		}
	}
}
