package croc

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/linksocks/linktransfer/third_party/croc/src/comm"
	"github.com/linksocks/linktransfer/third_party/croc/src/message"
)

func TestSenderResendsApprovalForSameReceiverAfterReconnect(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	client := &Client{
		Options:                  Options{IsSender: true, Ask: true},
		Step2FileInfoTransferred: true,
		senderApproved:           true,
		senderApprovedMachineID:  "receiver-a",
		Key:                      key,
		conn:                     []*comm.Comm{comm.New(local)},
		mutex:                    &sync.Mutex{},
		controlMu:                &sync.Mutex{},
		stop:                     newStop(context.Background()),
	}
	defer client.stop.Cancel()
	remote := comm.New(peer)
	type received struct {
		message message.Message
		err     error
	}
	response := make(chan received, 1)
	go func() {
		payload, _, _, err := remote.Read()
		if err != nil {
			response <- received{err: err}
			return
		}
		decoded, err := message.Decode(key, payload)
		response <- received{message: decoded, err: err}
	}()
	request, err := json.Marshal(RemoteFileRequest{MachineID: "receiver-a", ApprovalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := message.Encode(key, message.Message{Type: message.TypeRecipientReady, Bytes: request})
	if err != nil {
		t.Fatal(err)
	}
	if done, err := client.processMessage(payload); err != nil || done {
		t.Fatalf("same receiver reconnect was rejected: done=%v err=%v", done, err)
	}
	select {
	case got := <-response:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.message.Type != message.TypeApprovalAccepted {
			t.Fatalf("reconnect response type = %v, want approval acknowledgement", got.message.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("sender did not repeat approval acknowledgement to the same receiver")
	}
}

func TestSenderRejectsApprovalReplayFromDifferentReceiver(t *testing.T) {
	client := &Client{
		Options:                  Options{IsSender: true, Ask: true},
		Step2FileInfoTransferred: true,
		senderApproved:           true,
		senderApprovedMachineID:  "receiver-a",
		Key:                      []byte("0123456789abcdef0123456789abcdef"),
		mutex:                    &sync.Mutex{},
		stop:                     newStop(context.Background()),
	}
	request, err := json.Marshal(RemoteFileRequest{MachineID: "receiver-b", ApprovalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := message.Encode(client.Key, message.Message{Type: message.TypeRecipientReady, Bytes: request})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.processMessage(payload); err == nil {
		t.Fatal("sender accepted an approval replay from a different receiver")
	}
}
