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

// stop ends them and waits.
func (b *background) stop() {
	b.cancel()
	for _, stop := range b.stops {
		stop()
	}
	b.wait.Wait()
}

// Close stops the goroutines newHub started and waits for them. Call it before closing the stores.
func (h *hub) Close() {
	if h.shadow != nil {
		h.shadow.Close()
	}
	h.bg.stop()
}
