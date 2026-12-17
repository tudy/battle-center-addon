package main

import (
	"context"
	"sync"
)

// background is what newHub's goroutines run under: cancel ends them, stops end the ones that take a stop func,
// and wait returns once each has left its last look.
type background struct {
	ctx    context.Context
	cancel context.CancelFunc
	stops  []func()
	wait   sync.WaitGroup
}

// Close stops the goroutines newHub started and waits for them. Call it before closing the stores.
func (h *hub) Close() {
	h.bg.cancel()
	for _, stop := range h.bg.stops {
		stop()
	}
	h.bg.wait.Wait()
}
