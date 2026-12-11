package croc

import (
	"context"
	"testing"
)

func TestParentContextShutdownHandlesSimultaneousSignals(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stop := make(chan struct{})
	close(stop)

	called := false
	waitForParentContextShutdown(ctx, stop, func() {
		called = true
	})
	if !called {
		t.Fatal("parent cancellation was lost when stop signal was also ready")
	}
}

func TestParentContextShutdownStopsAfterNormalCompletion(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	close(stop)

	called := false
	waitForParentContextShutdown(ctx, stop, func() {
		called = true
	})
	if called {
		t.Fatal("parent cancellation callback ran after normal completion")
	}
}
