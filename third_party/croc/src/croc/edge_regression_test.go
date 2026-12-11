package croc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/message"
	"golang.org/x/time/rate"
)

func TestRejectConflictingRemoteFileNames(t *testing.T) {
	a, b := filepath.Join(t.TempDir(), "data.txt"), filepath.Join(t.TempDir(), "data.txt")
	if err := os.WriteFile(a, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := GetFilesInfo([]string{a, b}, false, false, nil); err == nil {
		t.Fatal("two distinct source files resolve to the same output path")
	}
}

func TestRejectInvalidChunkRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		file   int
		ranges []int64
	}{
		{"truncated", 0, []int64{32768, 0}},
		{"invalid_index", 1, nil},
		{"zero_count", 0, []int64{32768, 0, 0}},
		{"wrong_chunk_size", 0, []int64{1, 0, 1}},
		{"outside_file", 0, []int64{32768, 65536, 1}},
		{"overlapping", 0, []int64{32768, 0, 2, 32768, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("invalid request panicked: %v", r)
				}
			}()
			c, err := New(Options{IsSender: true, SharedSecret: "edge-test"})
			if err != nil {
				t.Fatal(err)
			}
			defer c.stop.Cancel()
			c.Key = make([]byte, 32)
			c.Step1ChannelSecured = true
			c.Step2FileInfoTransferred = true
			c.FilesToTransfer = []FileInfo{{Name: "file", Size: 65536}}
			raw, err := json.Marshal(RemoteFileRequest{FilesToTransferCurrentNum: tc.file, CurrentFileChunkRanges: tc.ranges})
			if err != nil {
				t.Fatal(err)
			}
			payload, err := message.Encode(c.Key, message.Message{Type: message.TypeRecipientReady, Bytes: raw})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.processMessage(payload); err == nil {
				t.Error("invalid request accepted")
			}
			if c.Step3RecipientRequestFile {
				t.Error("invalid request changed transfer state")
			}
		})
	}
}

func TestInterruptedReceiveClosesPartialFile(t *testing.T) {
	startPrivateRelay(t, "8461", "8462")
	name := fmt.Sprintf("croc-partial-%d", time.Now().UnixNano())
	src := filepath.Join(t.TempDir(), name)
	payload := bytes.Repeat([]byte("ab"), int(transferChunkSize)*2)
	if err := os.WriteFile(src, payload, 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(name)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	sender, receiver := newOverwriteGuardPair(t, ctx, "8461", false)
	sender.limiter = rate.NewLimiter(1024, int(transferChunkSize))
	started := make(chan *os.File, 1)
	receiver.fileOps.writeAt = func(file *os.File, data []byte, offset int64) (int, error) {
		n, err := file.WriteAt(data, offset)
		select {
		case started <- file:
		default:
		}
		return n, err
	}
	var captured *os.File
	observed := make(chan struct{})
	go func() {
		defer close(observed)
		select {
		case captured = <-started:
			cancel()
		case <-ctx.Done():
		}
	}()
	sendErr, recvErr := sendAndReceive(t, sender, receiver, src)
	<-observed
	if captured == nil {
		t.Fatal("no partial write observed")
	}
	defer captured.Close()
	if sendErr == nil && recvErr == nil {
		t.Fatal("interrupted transfer reported success")
	}
	if _, err := captured.Stat(); err == nil {
		t.Fatal("partial output file is still open after Receive returned")
	}
}

func TestThrottledTransferSurvivesIdleTimeout(t *testing.T) {
	startPrivateRelay(t, "8463", "8464")
	name := fmt.Sprintf("croc-slow-upload-%d", time.Now().UnixNano())
	src := filepath.Join(t.TempDir(), name)
	payload := bytes.Repeat([]byte("xy"), int(transferChunkSize))
	if err := os.WriteFile(src, payload, 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(name)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	sender, receiver := newOverwriteGuardPair(t, ctx, "8463", true)
	sender.limiter = rate.NewLimiter(rate.Limit(float64(transferChunkSize)/3), int(transferChunkSize))
	sender.stop.setIdleTimeout(1500 * time.Millisecond)
	receiver.stop.setIdleTimeout(1500 * time.Millisecond)
	sendErr, recvErr := sendAndReceive(t, sender, receiver, src)
	got, err := os.ReadFile(name)
	if sendErr != nil || recvErr != nil || err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("slow upload interrupted: send=%v recv=%v read=%v identical=%v", sendErr, recvErr, err, bytes.Equal(got, payload))
	}
}

func TestReconnectResumesVerifiedPartialFile(t *testing.T) {
	startPrivateRelay(t, "8465", "8466")
	for _, overwrite := range []bool{false, true} {
		t.Run(fmt.Sprint(overwrite), func(t *testing.T) {
			testReconnectResumesVerifiedPartialFile(t, "8465", overwrite, 0600, false)
		})
	}
}

func TestReconnectResumesReadOnlyFile(t *testing.T) {
	startPrivateRelay(t, "8495", "8496")
	for _, overwrite := range []bool{false, true} {
		for _, preserve := range []bool{false, true} {
			t.Run(fmt.Sprintf("overwrite_%v_preserve_%v", overwrite, preserve), func(t *testing.T) {
				testReconnectResumesVerifiedPartialFile(t, "8495", overwrite, 0400, preserve)
			})
		}
	}
}

func testReconnectResumesVerifiedPartialFile(t *testing.T, controlPort string, overwrite bool, sourceMode os.FileMode, preservePermissions bool) {
	name := fmt.Sprintf("croc-reconnect-%d", time.Now().UnixNano())
	src := filepath.Join(t.TempDir(), name)
	chunk := int(transferChunkSize)
	payload := append(append(bytes.Repeat([]byte{7}, chunk), bytes.Repeat([]byte{8}, chunk)...), bytes.Repeat([]byte{9}, chunk)...)
	if err := os.WriteFile(src, payload, sourceMode); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(name)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sender, receiver := newOverwriteGuardPair(t, ctx, controlPort, overwrite)
	receiver.Options.PreservePermissions = preservePermissions
	state := &ResumeState{}
	receiver.Options.ResumeState = state
	senderOptions, receiverOptions := sender.Options, receiver.Options
	sender.limiter = rate.NewLimiter(1024, chunk)
	firstWrite := make(chan struct{}, 1)
	receiver.fileOps.writeAt = func(file *os.File, data []byte, offset int64) (int, error) {
		n, err := file.WriteAt(data, offset)
		select {
		case firstWrite <- struct{}{}:
		default:
		}
		return n, err
	}
	interrupted := make(chan struct{})
	go func() {
		defer close(interrupted)
		select {
		case <-firstWrite:
			receiver.closeConnections()
		case <-ctx.Done():
		}
	}()
	sendErr, recvErr := sendAndReceive(t, sender, receiver, src)
	<-interrupted
	cancel()
	if sendErr == nil && recvErr == nil {
		t.Fatal("disconnected transfer reported success")
	}
	partial, err := os.ReadFile(name)
	if err != nil || len(partial) != len(payload) || !bytes.Equal(partial[:chunk], payload[:chunk]) || bytes.Equal(partial, payload) {
		t.Fatalf("unexpected partial file: size=%d err=%v", len(partial), err)
	}

	if info, err := os.Stat(name); err != nil || info.Mode().Perm()&0200 == 0 {
		t.Fatalf("partial file must remain writable: %v, %v", info, err)
	}

	old := os.Stdin
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = input
	defer func() { os.Stdin = old; input.Close() }()
	retryCtx, retryCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer retryCancel()
	receiverOptions.AutoResume = true
	nextSender, err := NewCtx(retryCtx, senderOptions)
	if err != nil {
		t.Fatal(err)
	}
	nextReceiver, err := NewCtx(retryCtx, receiverOptions)
	if err != nil {
		t.Fatal(err)
	}
	var offsets []int64
	nextReceiver.fileOps.writeAt = func(file *os.File, data []byte, offset int64) (int, error) {
		offsets = append(offsets, offset)
		return file.WriteAt(data, offset)
	}
	sendErr, recvErr = sendAndReceive(t, nextSender, nextReceiver, src)
	got, err := os.ReadFile(name)
	if sendErr != nil || recvErr != nil || err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("reconnect failed: send=%v recv=%v read=%v identical=%v", sendErr, recvErr, err, bytes.Equal(got, payload))
	}
	if info, err := os.Stat(name); err != nil || (preservePermissions && info.Mode().Perm() != sourceMode) || (!preservePermissions && info.Mode().Perm()&0200 == 0) {
		t.Fatalf("unexpected permissions after resume: %v, %v", info, err)
	}
	if len(offsets) != 2 || offsets[0] != transferChunkSize || offsets[1] != 2*transferChunkSize {
		t.Fatalf("resume wrote wrong chunks: %v", offsets)
	}
}
