package mirror

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A real get_states answer is about 257 KB; the websocket default read limit is 32 KB. This fake sends 1,000
// entities, over 300 KB, and the mirror must load all of them.
func TestSnapshotLoadsAnswerOver300KB(t *testing.T) {
	big := strings.Repeat("x", 320)
	states := make([]Entity, 1000)
	for i := range states {
		states[i] = Entity{EntityID: fmt.Sprintf("sensor.s%04d", i), State: "on", Attributes: map[string]any{"blob": big}}
	}
	f := &fake{
		states: func(int) []Entity { return states },
		after:  func(ctx context.Context, c *websocket.Conn, _ int) { <-ctx.Done() },
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	_, lines, stop := startMirror(t, srv, 10*time.Millisecond)
	defer stop()

	snap := next(t, lines)
	if snap.Type != "snapshot" || len(snap.States) != 1000 {
		t.Fatalf("snapshot has %d entities, want all 1000", len(snap.States))
	}
}

// A silent socket (the peer never answers pings) is dropped and redialled, not left hanging.
func TestSilentSocketIsRedialled(t *testing.T) {
	stuck := make(chan struct{})
	defer close(stuck)
	f := &fake{
		states: func(int) []Entity { return []Entity{kitchen("on")} },
		after: func(ctx context.Context, c *websocket.Conn, n int) {
			if n == 1 {
				<-stuck // never reads, so never answers the ping
				return
			}
			<-ctx.Done()
		},
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	m := New("ws"+strings.TrimPrefix(srv.URL, "http"), "test-token")
	m.backoff = func(int) time.Duration { return 10 * time.Millisecond }
	m.pingEvery = 50 * time.Millisecond
	lines := make(chan Line, 100)
	m.Subscribe(func(l Line) { lines <- l })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	if snap := next(t, lines); snap.Type != "snapshot" {
		t.Fatalf("first line = %+v, want a snapshot", snap)
	}
	if snap := next(t, lines); snap.Type != "snapshot" {
		t.Fatalf("after the silent socket, line = %+v, want a new snapshot", snap)
	}
}
