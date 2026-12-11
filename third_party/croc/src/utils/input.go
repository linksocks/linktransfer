package utils

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// ReadInput reads one line without consuming subsequent prompt responses.
func ReadInput(prompt string) (string, error) {
	return ReadInputContext(context.Background(), prompt)
}

// ReadInputContext waits for one answer, abandoning the read when the session ends.
func ReadInputContext(ctx context.Context, prompt string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, prompt)
	return readInputFile(ctx, os.Stdin)
}

func readInputLine(ctx context.Context, read func([]byte) (int, error)) (string, error) {
	var text strings.Builder
	var b [1]byte
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := read(b[:])
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		if n > 0 {
			if b[0] == '\n' {
				return strings.TrimSpace(text.String()), nil
			}
			text.WriteByte(b[0])
		}
		if err != nil {
			if errors.Is(err, io.EOF) && text.Len() > 0 {
				return strings.TrimSpace(text.String()), nil
			}
			return strings.TrimSpace(text.String()), err
		}
	}
}
