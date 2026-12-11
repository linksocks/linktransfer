package linktransfer

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestSendInstructionsIncludeAllSupportedShells(t *testing.T) {
	var output bytes.Buffer
	writeSendInstructions(&output, receiverCommands("abc123", tunnelOptions{URL: defaultWSURL, Threads: defaultThreads}))
	for _, shell := range []string{"POSIX", "PowerShell", "CMD"} {
		if !strings.Contains(output.String(), shell) {
			t.Fatalf("send instructions do not include %s: %q", shell, output.String())
		}
	}
}

func TestReceiverCommandsPreserveArgumentsForPOSIX(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("POSIX shell is not available")
	}
	values := []string{"space value", "dollar$sign", "bang!value", "backtick`value", "quote'\"value", "back\\slash", "percent%value", "caret^value", "amp&value", "paren(value)", "中文值", "line\nbreak", "trailing\\"}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			tunnel := tunnelOptions{URL: "wss://relay.example/path?token=a&mode=b", Threads: 8, DirectMode: "relay-only"}
			args := receiverCommandArgs(value, tunnel)
			hint := renderReceiverCommand(args, receiverShellPOSIX)
			out, err := exec.Command(sh, "-c", `lt() { printf '%s\000' "$@"; }; `+hint).Output()
			if err != nil {
				t.Fatalf("execute receiver command: %v", err)
			}
			parts := bytes.Split(bytes.TrimSuffix(out, []byte{0}), []byte{0})
			got := make([]string, len(parts))
			for i, part := range parts {
				got[i] = string(part)
			}
			if !reflect.DeepEqual(got, args[1:]) {
				t.Fatalf("receiver arguments = %q, want %q", got, args[1:])
			}
		})
	}
}

func TestPowerShellReceiverCommandQuotesArguments(t *testing.T) {
	args := receiverCommandArgs("code with 'quotes' & $value", tunnelOptions{URL: "wss://relay.example/path?x=1&y=two", Threads: 8, DirectMode: "relay-only"})
	command := renderReceiverCommand(args, receiverShellPowerShell)
	if !strings.HasPrefix(command, "& 'lt' 'recv'") {
		t.Fatalf("PowerShell command is not invokable: %s", command)
	}
	if !strings.Contains(command, "'code with ''quotes'' & $value'") {
		t.Fatalf("PowerShell command did not safely quote code: %s", command)
	}
	if !strings.Contains(command, "'wss://relay.example/path?x=1&y=two'") {
		t.Fatalf("PowerShell command did not preserve URL: %s", command)
	}
}

func TestCMDReceiverCommandUsesEncodedPowerShellArguments(t *testing.T) {
	args := receiverCommandArgs("code %PATH% ! ^ & 'quoted'", tunnelOptions{URL: "wss://relay.example/path?x=100%25&y=a&z=b", Threads: 8, DirectMode: "relay-only"})
	command := renderReceiverCommand(args, receiverShellCMD)
	const prefix = "powershell.exe -NoLogo -NoProfile -NonInteractive -EncodedCommand "
	if !strings.HasPrefix(command, prefix) {
		t.Fatalf("CMD command does not use a safe encoded invocation: %s", command)
	}
	encoded := strings.TrimPrefix(command, prefix)
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	units := make([]uint16, len(payload)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(payload[i*2:])
	}
	script := string(utf16.Decode(units))
	for _, value := range args {
		if !strings.Contains(script, quotePowerShellArg(value)) {
			t.Fatalf("encoded CMD script does not contain safely quoted argument %q: %s", value, script)
		}
	}
}
