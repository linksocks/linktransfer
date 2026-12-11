package linktransfer

import (
	"bytes"
	"strings"
	"testing"
)

func TestSendInstructionsRemainVisibleInQuietMode(t *testing.T) {
	var output bytes.Buffer
	writeSendInstructions(&output, receiverCommands("secret", tunnelOptions{URL: defaultWSURL, Threads: defaultThreads}))
	if !strings.Contains(output.String(), "secret") || !strings.Contains(output.String(), "PowerShell") || !strings.Contains(output.String(), "CMD") {
		t.Fatalf("quiet-mode send instructions = %q", output.String())
	}
}

func TestTransferCompletionRemainsVisibleInQuietMode(t *testing.T) {
	var output bytes.Buffer
	writeTransferComplete(&output)
	if !strings.Contains(output.String(), "Transfer complete.") {
		t.Fatalf("quiet-mode completion output = %q", output.String())
	}
}
