package message

import "testing"

func TestDecodeRejectsTruncatedCompressedMessage(t *testing.T) {
	m := Message{Type: TypeProgress, Num: 42}
	b, err := Encode(nil, m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(nil, b[:len(b)-1]); err == nil {
		t.Fatal("truncated deflate stream was accepted")
	}
}
