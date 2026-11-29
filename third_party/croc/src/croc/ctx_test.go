package croc

import (
	"context"
	"sync"
	"testing"
)

func TestStopCancelConcurrent(t *testing.T) {
	stop := newStop(context.Background())
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stop.Cancel()
		}()
	}
	wg.Wait()
	select {
	case <-stop.ctx.Done():
	default:
		t.Fatal("Cancel() did not cancel the stop context")
	}
}
