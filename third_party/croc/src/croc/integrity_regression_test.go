package croc

import (
	"bytes"
	"context"
	"fmt"
	"github.com/linksocks/linktransfer/third_party/croc/src/comm"
	"github.com/linksocks/linktransfer/third_party/croc/src/crypt"
	"github.com/linksocks/linktransfer/third_party/croc/src/message"
	"github.com/linksocks/linktransfer/third_party/croc/src/utils"
	"github.com/schollz/progressbar/v3"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestThrottleValidation(t *testing.T) {
	for _, input := range []string{"0k", "abc", "1", "-1k", "9223372036854775807g", "2g"} {
		t.Run(input, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("invalid throttle panicked: %v", r)
				}
			}()
			c, err := New(Options{IsSender: true, SharedSecret: "review-test", ThrottleUpload: input})
			valid := input == "1" || input == "2g"
			if !valid && err == nil {
				t.Error("invalid throttle accepted")
			}
			if valid && (err != nil || c.limiter == nil) {
				t.Fatalf("valid throttle rejected or ignored: %v", err)
			}
			if valid && err == nil && input == "1" && float64(c.limiter.Limit()) != 1 {
				t.Errorf("limit = %v", c.limiter.Limit())
			}
			if valid && err == nil && input == "2g" && float64(c.limiter.Limit()) != 2147483648 {
				t.Errorf("limit = %v", c.limiter.Limit())
			}
		})
	}
}

func TestQuietDoesNotReplaceStderr(t *testing.T) {
	original := os.Stderr
	defer func() {
		if os.Stderr != original {
			os.Stderr.Close()
		}
		os.Stderr = original
	}()
	_, err := New(Options{IsSender: true, SharedSecret: "review-test", Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if os.Stderr != original {
		t.Fatal("client construction replaced process stderr")
	}
}

func TestAutoResumeProtectsUnstartedFile(t *testing.T) {
	startPrivateRelay(t, "8451", "8452")
	name := "croc-resume-authorization-" + fmt.Sprint(time.Now().UnixNano())
	source := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(source, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("valuable original"), 0644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(name)
	originalStdin := os.Stdin
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = input
	defer func() { os.Stdin = originalStdin; input.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sender, receiver := newOverwriteGuardPair(t, ctx, "8451", false)
	receiver.Options.AutoResume = true
	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	data, err := os.ReadFile(name)
	if sendErr != nil || recvErr != nil || err != nil || string(data) != "valuable original" {
		t.Fatalf("send=%v recv=%v existing=%q err=%v", sendErr, recvErr, data, err)
	}
}

func TestCompletionControlFailureReleasesMutex(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "file")
	expected := []byte("payload")
	if err := os.WriteFile(filePath, expected, 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := utils.HashFile(filePath, "xxhash")
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(filePath, os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	c, err := New(Options{IsSender: true, SharedSecret: "review-test", NoCompress: true, HashAlgorithm: "xxhash"})
	if err != nil {
		t.Fatal(err)
	}
	c.Options.IsSender = false
	c.Key = make([]byte, 32)
	c.FilesToTransfer = []FileInfo{{FolderRemote: filepath.Dir(filePath), Name: filepath.Base(filePath), Size: int64(len(expected)), Hash: hash}}
	c.CurrentFile = file
	c.receivedChunks = make(map[int64]struct{})
	c.receiveExpected = 1
	c.bar = progressbar.NewOptions64(int64(len(expected)), progressbar.OptionSetWriter(io.Discard))
	left, right := net.Pipe()
	right.Close()
	c.conn[0] = comm.New(left)
	defer left.Close()
	dataLeft, dataRight := net.Pipe()
	defer dataLeft.Close()
	defer dataRight.Close()
	c.conn[1] = comm.New(dataLeft)
	packet, err := crypt.Encrypt(append(make([]byte, 8), expected...), c.Key)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { c.receiveData(0); close(done) }()
	if err := comm.New(dataRight).Send(packet); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("receiver did not exit after control failure")
	}
	if !c.mutex.TryLock() {
		t.Fatal("receiver returned with mutex locked")
	}
	c.mutex.Unlock()
}

func TestReceiveDataRejectsInvalidCiphertextWithoutPanicking(t *testing.T) {
	client, err := New(Options{SharedSecret: "review-test", Curve: "p256", NoCompress: true, SilenceInstructions: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client.stop = newStop(ctx)
	client.Key = make([]byte, 32)
	left, right := net.Pipe()
	client.conn[1] = comm.New(left)
	defer right.Close()

	panics := make(chan any, 1)
	go func() {
		defer func() { panics <- recover() }()
		client.receiveData(0)
	}()
	if err := comm.New(right).Send([]byte("invalid encrypted frame")); err != nil {
		t.Fatal(err)
	}
	select {
	case panicValue := <-panics:
		if panicValue != nil {
			t.Fatalf("receiveData panicked on invalid ciphertext: %v", panicValue)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("receiveData did not stop after invalid ciphertext")
	}
	if client.stop.ctx.Err() == nil {
		t.Fatal("receiveData did not cancel the transfer after invalid ciphertext")
	}
	if client.transferError() == nil {
		t.Fatal("receiveData did not preserve the invalid-frame error")
	}
}

func TestReceiveDataPreservesMalformedFrameErrors(t *testing.T) {
	cases := []struct {
		name       string
		payload    []byte
		noCompress bool
		fileSize   int64
	}{
		{name: "decompression", payload: []byte("not a compressed frame")},
		{name: "short frame", payload: []byte{1, 2, 3}, noCompress: true},
		{name: "invalid chunk range", payload: append([]byte{1, 0, 0, 0, 0, 0, 0, 0}, 'x'), noCompress: true, fileSize: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, err := New(Options{SharedSecret: "review-test", Curve: "p256", NoCompress: tc.noCompress, SilenceInstructions: true})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client.stop = newStop(ctx)
			defer client.stop.Cancel()
			client.Key = make([]byte, 32)
			if tc.fileSize > 0 {
				file, err := os.CreateTemp(t.TempDir(), "malformed-frame")
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				client.CurrentFile = file
				client.FilesToTransfer = []FileInfo{{Size: tc.fileSize}}
			}
			left, right := net.Pipe()
			client.conn[1] = comm.New(left)
			defer left.Close()
			defer right.Close()

			panics := make(chan any, 1)
			go func() {
				defer func() { panics <- recover() }()
				client.receiveData(0)
			}()
			packet, err := crypt.Encrypt(tc.payload, client.Key)
			if err != nil {
				t.Fatal(err)
			}
			if err := comm.New(right).Send(packet); err != nil {
				t.Fatal(err)
			}
			select {
			case panicValue := <-panics:
				if panicValue != nil {
					t.Fatalf("receiveData panicked: %v", panicValue)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("receiveData did not stop after malformed frame")
			}
			if client.transferError() == nil {
				t.Fatal("malformed frame error was not preserved")
			}
		})
	}
}

func TestThrottledSendStopsOnCancel(t *testing.T) {
	c, err := New(Options{IsSender: true, SharedSecret: "review-test", NoCompress: true, ThrottleUpload: "1k", RelayPorts: []string{"data"}})
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.CreateTemp(t.TempDir(), "throttle")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.Write(make([]byte, 2048)); err != nil {
		t.Fatal(err)
	}
	c.fread = file
	c.FilesToTransfer = []FileInfo{{Size: 2048}}
	if !c.limiter.AllowN(time.Now(), c.limiter.Burst()) {
		t.Fatal("could not consume initial burst")
	}
	c.sendWG.Add(1)
	done := make(chan struct{})
	go func() { c.sendData(0); close(done) }()
	deadline := time.Now().Add(time.Second)
	for c.limiter.Tokens() >= 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if c.limiter.Tokens() >= 0 {
		c.stop.Cancel()
		t.Fatal("sender did not enter limiter wait")
	}
	c.stop.Cancel()
	select {
	case <-done:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("limiter wait ignored cancellation")
	}
}

func TestVerifiedResumeSelectsOnlyCorruptBlocks(t *testing.T) {
	size := int(transferChunkSize)
	src := filepath.Join(t.TempDir(), "source")
	dst := filepath.Join(t.TempDir(), "target")
	good := append(append(bytes.Repeat([]byte{1}, size), bytes.Repeat([]byte{2}, size)...), bytes.Repeat([]byte{3}, size)...)
	bad := append(append(bytes.Repeat([]byte{9}, size), make([]byte, size)...), bytes.Repeat([]byte{3}, size)...)
	if err := os.WriteFile(src, good, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, bad, 0600); err != nil {
		t.Fatal(err)
	}
	block, digests, err := buildResumeManifest(context.Background(), src, int64(len(good)), maxResumeManifestBytes)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ranges, err := verifiedMissingRanges(context.Background(), f, FileInfo{Size: int64(len(good)), ResumeBlockSize: block, ResumeHashes: digests})
	if err != nil || !slices.Equal(ranges, []int64{transferChunkSize, 0, 2}) {
		t.Fatalf("ranges=%v err=%v", ranges, err)
	}
}

func TestSlowChecksumKeepsSenderAlive(t *testing.T) {
	startPrivateRelay(t, "8453", "8454")
	name := "croc-slow-checksum-" + fmt.Sprint(time.Now().UnixNano())
	source := filepath.Join(t.TempDir(), name)
	payload := []byte("slow disk verification")
	if err := os.WriteFile(source, payload, 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(name)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sender, receiver := newOverwriteGuardPair(t, ctx, "8453", true)
	sender.stop.setIdleTimeout(1500 * time.Millisecond)
	originalHash := receiver.stop.hashRoot
	receiver.stop.hashRoot = func(root *os.Root, filename, algorithm string, progress ...bool) ([]byte, error) {
		select {
		case <-time.After(3500 * time.Millisecond):
		case <-receiver.stop.ctx.Done():
			return nil, receiver.stop.ctx.Err()
		}
		return originalHash(root, filename, algorithm, progress...)
	}
	sendErr, recvErr := sendAndReceive(t, sender, receiver, source)
	data, err := os.ReadFile(name)
	if sendErr != nil || recvErr != nil || err != nil || !bytes.Equal(data, payload) {
		t.Fatalf("slow verification interrupted: send=%v recv=%v read=%v", sendErr, recvErr, err)
	}
}

func TestCancelBlockedControlWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := NewCtx(ctx, Options{IsSender: true, SharedSecret: "review-test"})
	if err != nil {
		t.Fatal(err)
	}
	c.Key = make([]byte, 32)
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	c.conn[0] = comm.New(left)
	done := make(chan error, 1)
	go func() { done <- c.sendControl(message.Message{Type: message.TypeProgress, Num: 1}) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("blocked control write succeeded after cancellation")
		}
	case <-time.After(500 * time.Millisecond):
		right.Close()
		<-done
		t.Fatal("control write ignored cancellation")
	}
}
