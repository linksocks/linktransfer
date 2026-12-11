package croc

import (
	"fmt"
	"io"
)

func generatePAKESalt(reader io.Reader) ([]byte, error) {
	salt := make([]byte, 8)
	if _, err := io.ReadFull(reader, salt); err != nil {
		return nil, fmt.Errorf("can't generate random numbers: %w", err)
	}
	return salt, nil
}
