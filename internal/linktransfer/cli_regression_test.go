package linktransfer

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSendRejectsMixedTextAndPaths(t *testing.T) {
	for _, text := range []string{"sample text", ""} {
		t.Run(text, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			cmd := newSendCmd(ctx)
			cmd.SetArgs([]string{"--text", text, filepath.Join(t.TempDir(), "file.txt")})
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), "cannot combine --text with file or directory paths") {
				t.Fatalf("expected mixed-mode argument error, got %v", err)
			}
		})
	}
}

func TestCurrentBinaryCLI(t *testing.T) {
	binary := os.Getenv("LT_CURRENT_BINARY")
	if binary == "" {
		t.Skip("set LT_CURRENT_BINARY to test the compiled client")
	}
	for _, tc := range []struct {
		name        string
		text        bool
		senderAsk   bool
		receiverAsk bool
		senderYes   bool
		receiverYes bool
		decline     bool
	}{
		{name: "text_only", text: true},
		{name: "quiet_receiver_ask", receiverAsk: true},
		{name: "quiet_sender_ask", senderAsk: true},
		{name: "quiet_neither_ask"},
		{name: "quiet_both_ask", senderAsk: true, receiverAsk: true},
		{name: "sender_yes_receiver_ask", senderAsk: true, senderYes: true, receiverAsk: true},
		{name: "receiver_yes_sender_ask", receiverAsk: true, receiverYes: true, senderAsk: true},
		{name: "quiet_receiver_decline", receiverAsk: true, decline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wsURL := startLocalWSRelay(t)
			source := filepath.Join(t.TempDir(), "file.txt")
			mustWriteFile(t, source, "file content")
			output := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			common := []string{"--code", newE2ECode(), "--url", wsURL, "--direct-mode", "relay-only", "--quiet"}
			sendArgs := append([]string{"send"}, common...)
			recvArgs := append(append([]string{"recv"}, common...), "--out", output)
			if tc.text {
				sendArgs = append(sendArgs, "--text", "sample text")
			} else {
				sendArgs = append(sendArgs, source)
			}
			if tc.senderAsk {
				sendArgs = append(sendArgs, "--ask")
			}
			if tc.receiverAsk {
				recvArgs = append(recvArgs, "--ask")
			}
			if tc.senderYes {
				sendArgs = append(sendArgs, "--yes")
			}
			if tc.receiverYes {
				recvArgs = append(recvArgs, "--yes")
			}
			send := exec.CommandContext(ctx, binary, sendArgs...)
			recv := exec.CommandContext(ctx, binary, recvArgs...)
			send.Dir = t.TempDir()
			recv.Dir = t.TempDir()
			send.Env = append(os.Environ(), "LINKSOCKS_TOKEN="+e2eTunnelToken)
			recv.Env = send.Env
			wantSenderPrompt := tc.senderAsk && !tc.senderYes
			wantReceiverPrompt := tc.receiverAsk && !tc.receiverYes
			if wantSenderPrompt {
				send.Stdin = strings.NewReader("y\n")
			}
			if wantReceiverPrompt {
				recv.Stdin = strings.NewReader("y\n")
			}
			if tc.decline {
				recv.Stdin = strings.NewReader("n\n")
			}
			var sendOut, sendErr, recvOut, recvErr bytes.Buffer
			send.Stdout, send.Stderr = &sendOut, &sendErr
			recv.Stdout, recv.Stderr = &recvOut, &recvErr
			sd, rd := make(chan error, 1), make(chan error, 1)
			go func() { sd <- send.Run() }()
			time.Sleep(500 * time.Millisecond)
			go func() { rd <- recv.Run() }()
			se, re := <-sd, <-rd
			if prompted := strings.Contains(sendErr.String(), "Send to machine"); prompted != wantSenderPrompt {
				t.Errorf("sender confirmation: got %v, want %v, log=%q", prompted, wantSenderPrompt, sendErr.String())
			}
			if prompted := strings.Contains(recvErr.String(), "(Y/n)"); prompted != wantReceiverPrompt {
				t.Errorf("receiver confirmation: got %v, want %v, log=%q", prompted, wantReceiverPrompt, recvErr.String())
			}
			if tc.decline {
				if se == nil || re == nil || ctx.Err() != nil {
					t.Fatalf("declined transfer: sender=%v receiver=%v context=%v", se, re, ctx.Err())
				}
				if _, err := os.Stat(filepath.Join(output, "file.txt")); !os.IsNotExist(err) {
					t.Fatalf("declined transfer created a file: %v", err)
				}
				return
			}
			if se != nil || re != nil {
				t.Fatalf("send=%v recv=%v; sender=%s receiver=%s", se, re, sendErr.String(), recvErr.String())
			}
			if tc.text {
				if recvOut.String() != "sample text" {
					t.Fatalf("received text=%q", recvOut.String())
				}
			} else {
				got, err := os.ReadFile(filepath.Join(output, "file.txt"))
				if err != nil || string(got) != "file content" {
					t.Fatalf("received file=%q err=%v", got, err)
				}
				if recvOut.Len() != 0 {
					t.Fatalf("file transfer wrote to stdout: %q", recvOut.String())
				}
			}
			for _, log := range []string{sendErr.String(), recvErr.String()} {
				if strings.Contains(log, "Connecting to") {
					t.Errorf("quiet transfer printed connection progress: %q", log)
				}
			}
			if !strings.Contains(sendErr.String(), "Transfer complete.") || !strings.Contains(recvErr.String(), "Transfer complete.") {
				t.Errorf("quiet transfer omitted completion status: sender=%q receiver=%q", sendErr.String(), recvErr.String())
			}
		})
	}
}
