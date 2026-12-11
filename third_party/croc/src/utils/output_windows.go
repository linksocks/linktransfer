package utils

import (
	"context"
	"errors"
	"io"
	"os"
)

func CopyToFileContext(ctx context.Context, dst *os.File, src io.Reader) error {
	return withCancelableFileIO(ctx, dst, func() error {
		_, err := io.Copy(dst, contextReader{ctx: ctx, Reader: src})
		return errors.Join(ctx.Err(), err)
	})
}
