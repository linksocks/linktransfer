package linktransfer

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCurrentBinaryContainerDestination(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	image := os.Getenv("LT_TEST_DOCKER_IMAGE")
	if binary == "" || image == "" {
		t.Skip("set LT_CURRENT_BINARY and LT_TEST_DOCKER_IMAGE to an available Linux container image")
	}
	for _, kind := range []string{"same_root", "nested_root", "disjoint"} {
		t.Run(kind, func(t *testing.T) {
			ws := startLocalWSRelay(t)
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			root := t.TempDir()
			project := filepath.Join(root, "project")
			out := t.TempDir()
			plain := filepath.Join(root, "data.txt")
			mustWriteFile(t, plain, "first")
			mustWriteFile(t, filepath.Join(project, "a.txt"), "first ZIP entry")
			mustWriteFile(t, filepath.Join(project, "z.txt"), "new ZIP entry")
			mustWriteFile(t, filepath.Join(out, "project", "z.txt"), "old ZIP entry")
			commonA := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			sendA := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, commonA...), "--zip", plain, project), false)
			waitReconnectLog(t, sendA, "Ready to send", 1)
			recvA := startReconnectProcess(t, ctx, binary, append(append([]string{"recv"}, commonA...), "--out", out), true)
			waitReconnectLog(t, recvA, "Overwrite 'project/z.txt'", 1)
			name, mount := "data.txt", out
			target := filepath.Join(out, name)
			if kind == "nested_root" {
				name, mount = "a.txt", filepath.Join(out, "project")
				target = filepath.Join(mount, name)
			} else if kind == "disjoint" {
				name = "unrelated.txt"
			}
			other := filepath.Join(t.TempDir(), name)
			mustWriteFile(t, other, "second")
			commonB := []string{"--url", ws, "--code", newE2ECode(), "--direct-mode", "relay-only"}
			sendB := startReconnectProcess(t, ctx, binary, append(append([]string{"send"}, commonB...), other), false)
			waitReconnectLog(t, sendB, "Ready to send", 1)
			container := "lt-test-" + newE2ECode()
			defer exec.Command("docker", "rm", "-f", container).Run()
			args := []string{"run", "--pull=never", "--rm", "--name", container, "--network", "host", "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "-e", "LINKSOCKS_TOKEN=" + e2eTunnelToken, "-v", binary + ":/lt:ro", "-v", mount + ":/data", "-w", "/data", "--entrypoint", "/lt", image, "recv"}
			args = append(args, commonB...)
			args = append(args, "--out", "/data", "--overwrite")
			log, recvErr := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
			<-sendB.done
			if kind == "disjoint" {
				if sendB.err != nil || recvErr != nil {
					t.Errorf("disjoint container transfer failed: %v %v %s", sendB.err, recvErr, log)
				}
			} else if sendB.err == nil || recvErr == nil || !strings.Contains(string(log), "another transfer") {
				t.Errorf("container bypassed reservation: %v %v %s", sendB.err, recvErr, log)
			}
			if _, err := fmt.Fprintln(recvA.input, "y"); err != nil {
				t.Fatal(err)
			}
			<-recvA.done
			<-sendA.done
			if sendA.err != nil || recvA.err != nil {
				t.Errorf("first transfer failed: %v %v", sendA.err, recvA.err)
			}
			want := "first"
			if kind == "nested_root" {
				want = "first ZIP entry"
			}
			if kind != "disjoint" {
				data, err := os.ReadFile(target)
				if err != nil || string(data) != want {
					t.Errorf("destination overwritten: %q (%v)", data, err)
				}
			}
		})
	}
}
