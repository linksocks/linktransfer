package linktransfer

import (
	"bytes"
	"os/exec"
	"reflect"
	"testing"
)

func TestRecvCommandShellRoundTrip(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("POSIX shell is not available")
	}
	t.Setenv("LT_HINT_TEST", "expanded")
	url := "wss://relay.example/path?token=$LT_HINT_TEST&mode=relay"
	for _, tc := range []struct {
		name string
		code string
	}{
		{"ordinary", "abc123"},
		{"spaces", "abc 123"},
		{"dollar", "share-$LT_HINT_TEST"},
		{"backtick", "share-`printf expanded`"},
		{"quotes", "share-'\"$LT_HINT_TEST"},
		{"backslash", "share-\\literal"},
		{"exclamation", "share-!123"},
		{"leading_hyphen", "-example-code"},
		{"leading_double_hyphen", "--example-code"},
		{"surrounding_spaces", " abc123 "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hint := recvCommand(tc.code, tunnelOptions{URL: url, Threads: 8, DirectMode: "relay-only"})
			out, err := exec.Command(sh, "-c", `lt() { printf '%s\000' "$@"; }; `+hint).Output()
			if err != nil {
				t.Fatalf("execute receiver command: %v", err)
			}
			parts := bytes.Split(bytes.TrimSuffix(out, []byte{0}), []byte{0})
			got := make([]string, len(parts))
			for i, part := range parts {
				got[i] = string(part)
			}
			want := []string{"recv", tc.code, "--url", url, "--threads", "8", "--direct-mode", "relay-only"}
			if tc.name == "leading_hyphen" || tc.name == "leading_double_hyphen" || tc.name == "surrounding_spaces" {
				want = []string{"recv", "--code", tc.code, "--url", url, "--threads", "8", "--direct-mode", "relay-only"}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("receiver arguments = %q, want %q", got, want)
			}
		})
	}
}
