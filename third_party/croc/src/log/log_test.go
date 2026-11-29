package log

import (
	"io"
	"sync"
	"testing"
)

func TestConcurrentLoggingAndLevelChanges(t *testing.T) {
	SetOutput(io.Discard)
	SetLevel("error")

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				Debugf("debug %d", j)
				Tracef("trace %d", j)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			SetLevel("debug")
			SetLevel("warn")
		}
	}()
	wg.Wait()
}
