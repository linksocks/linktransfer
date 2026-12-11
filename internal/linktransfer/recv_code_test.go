package linktransfer

import "testing"

func TestResolveRecvCodePreservesExplicitWhitespace(t *testing.T) {
	code, err := resolveRecvCode("", []string{" abc123 "}, "")
	if err != nil {
		t.Fatal(err)
	}
	if code != " abc123 " {
		t.Fatalf("resolved code = %q, want %q", code, " abc123 ")
	}
}

func TestResolveRecvCodePreservesEnvironmentWhitespace(t *testing.T) {
	code, err := resolveRecvCode("", nil, " abc123 ")
	if err != nil {
		t.Fatal(err)
	}
	if code != " abc123 " {
		t.Fatalf("resolved code = %q, want %q", code, " abc123 ")
	}
}

func TestResolveRecvCodeRejectsMissingValue(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		env  string
	}{
		{name: "empty argument", args: []string{""}},
		{name: "missing argument"},
		{name: "empty environment", env: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := resolveRecvCode("", tc.args, tc.env); err == nil {
				t.Fatal("resolveRecvCode() accepted an empty code")
			}
		})
	}
}
