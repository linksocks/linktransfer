package linktransfer

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
)

func randomCodeFrom(reader io.Reader) (string, error) {
	b := make([]byte, 8)
	if _, err := io.ReadFull(reader, b); err != nil {
		return "", fmt.Errorf("generate transfer code: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func getRandomCode() (string, error) {
	return randomCodeFrom(rand.Reader)
}
