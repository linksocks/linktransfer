package croc

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/linksocks/linktransfer/third_party/croc/src/message"
)

func TestSenderInfoUsesExplicitApprovalRequirement(t *testing.T) {
	if _, ok := reflect.TypeOf(SenderInfo{}).FieldByName("Ask"); ok {
		t.Fatal("SenderInfo still contains the legacy Ask field")
	}
	payload, err := json.Marshal(SenderInfo{SenderApprovalRequired: true})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatal(err)
	}
	var required bool
	if err := json.Unmarshal(fields["senderApprovalRequired"], &required); err != nil || !required {
		t.Fatalf("senderApprovalRequired was not serialized: %s (%v)", payload, err)
	}
	if _, ok := fields["ask"]; ok {
		t.Fatalf("legacy ask field remains in SenderInfo JSON: %s", payload)
	}
}

func TestProcessMessageFileInfoRejectsLegacyAskField(t *testing.T) {
	client := &Client{Options: Options{NoPrompt: true}, mutex: &sync.Mutex{}, stop: newStop(context.Background())}
	done, err := client.processMessageFileInfo(message.Message{Bytes: []byte(`{"ask":true}`)})
	if !done || err == nil || !strings.Contains(strings.ToLower(err.Error()), "legacy") {
		t.Fatalf("processMessageFileInfo() = (%v, %v), want legacy protocol rejection", done, err)
	}
}

func TestSenderRejectsRecipientRequestBeforeApproval(t *testing.T) {
	client := &Client{Options: Options{IsSender: true, Ask: true, NoPrompt: true}, Step2FileInfoTransferred: true, Key: []byte("0123456789abcdef0123456789abcdef"), mutex: &sync.Mutex{}, stop: newStop(context.Background())}
	request, err := json.Marshal(RemoteFileRequest{MachineID: "receiver-b", FilesToTransferCurrentNum: 0})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := message.Encode(client.Key, message.Message{Type: message.TypeRecipientReady, Bytes: request})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.processMessage(payload); err == nil || !strings.Contains(strings.ToLower(err.Error()), "approval") {
		t.Fatalf("processMessage() error = %v, want missing sender approval", err)
	}
	if client.senderApproved || client.Step3RecipientRequestFile {
		t.Fatal("sender accepted a recipient request before approval")
	}
}

func TestSenderRejectsUnexpectedApprovalRequest(t *testing.T) {
	client := &Client{Options: Options{IsSender: true, NoPrompt: true}, Step2FileInfoTransferred: true, Key: []byte("0123456789abcdef0123456789abcdef"), mutex: &sync.Mutex{}, stop: newStop(context.Background())}
	request, err := json.Marshal(RemoteFileRequest{MachineID: "receiver-a", ApprovalOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := message.Encode(client.Key, message.Message{Type: message.TypeRecipientReady, Bytes: request})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.processMessage(payload); err == nil {
		t.Fatal("sender accepted an approval request when --ask was disabled")
	}
}

func TestSenderApprovalIsBoundToReceiverMachine(t *testing.T) {
	client := &Client{senderApproved: true, senderApprovedMachineID: "receiver-a"}
	if client.senderApprovalMatches("receiver-b") {
		t.Fatal("sender approval was reused for a different receiver")
	}
	if !client.senderApprovalMatches("receiver-a") {
		t.Fatal("sender approval was not retained for the same receiver")
	}
}
