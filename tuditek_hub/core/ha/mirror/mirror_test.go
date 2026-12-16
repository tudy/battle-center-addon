package mirror

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fake answers like Home Assistant's websocket on 127.0.0.1. Connection n answers get_states with states(n), then
// runs after(n) with the connection open; when after returns, the connection closes.
type fake struct {
	conns  atomic.Int32
	states func(n int) []Entity
	after  func(ctx context.Context, c *websocket.Conn, n int)
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n := int(f.conns.Add(1))
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := r.Context()
	_ = write(ctx, c, map[string]any{"type": "auth_required"})
	if _, err := read(ctx, c); err != nil { // the auth message
		return
	}
	_ = write(ctx, c, map[string]any{"type": "auth_ok"})
	for {
		in, err := read(ctx, c)
		if err != nil {
			return
		}
		var result any
		switch in.Type {
		case "get_config":
			result = map[string]any{"time_zone": "America/Toronto"}
		case "subscribe_events":
			result = nil
		case "get_states":
			result = f.states(n)
		}
		_ = write(ctx, c, map[string]any{"id": in.ID, "type": "result", "success": true, "result": result})
		if in.Type == "get_states" {
			break
		}
	}
	if f.after != nil {
		f.after(ctx, c, n)
	}
}

func kitchen(state string) Entity {
	return Entity{EntityID: "light.kitchen", State: state, Attributes: map[string]any{"friendly_name": "Kitchen"}}
}

// startMirror runs a mirror against srv and returns its lines and a stop function.
func startMirror(t *testing.T, srv *httptest.Server, wait time.Duration) (*Mirror, <-chan Line, func()) {
	t.Helper()
	m := New("ws"+strings.TrimPrefix(srv.URL, "http"), "test-token")
	m.backoff = func(int) time.Duration { return wait }
	lines := make(chan Line, 100)
	m.Subscribe(func(l Line) { lines <- l })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = m.Run(ctx); close(done) }()
	return m, lines, func() { cancel(); <-done }
}

func next(t *testing.T, lines <-chan Line) Line {
	t.Helper()
	select {
	case l := <-lines:
		return l
	case <-time.After(5 * time.Second):
		t.Fatal("no line within 5 s")
		return Line{}
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSnapshotOnConnectThenStateLine(t *testing.T) {
	f := &fake{
		states: func(int) []Entity { return []Entity{kitchen("on")} },
		after: func(ctx context.Context, c *websocket.Conn, _ int) {
			_ = write(ctx, c, map[string]any{"id": 4, "type": "event", "event": map[string]any{
				"event_type": "state_changed",
				"data":       map[string]any{"entity_id": "light.kitchen", "new_state": kitchen("off")},
			}})
			<-ctx.Done()
		},
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	m, lines, stop := startMirror(t, srv, 10*time.Millisecond)
	defer stop()

	snap := next(t, lines)
	if snap.Type != "snapshot" || len(snap.States) != 1 || snap.States[0].State != "on" {
		t.Fatalf("first line = %+v, want a snapshot with the kitchen light on", snap)
	}
	st := next(t, lines)
	if st.Type != "state" || st.EntityID != "light.kitchen" || st.State == nil || *st.State != "off" {
		t.Fatalf("second line = %+v, want kitchen light off", st)
	}
	if got := m.TimeZone().String(); got != "America/Toronto" {
		t.Fatalf("time zone = %s, want America/Toronto", got)
	}
	states, stale, at := m.Entities()
	if stale || at == 0 || len(states) != 1 || states[0].State != "off" {
		t.Fatalf("Entities = %+v stale=%v at=%d, want the light off and not stale", states, stale, at)
	}
	b, _ := json.Marshal(st)
	if !strings.Contains(string(b), `"state":"off"`) || !strings.Contains(string(b), `"entityId":"light.kitchen"`) {
		t.Fatalf("state line JSON = %s", b)
	}
}

func TestStaleWhileDisconnectedThenSnapshotAfterReconnect(t *testing.T) {
	f := &fake{
		states: func(n int) []Entity {
			if n == 1 {
				return []Entity{kitchen("on")}
			}
			return []Entity{kitchen("off")}
		},
		after: func(ctx context.Context, c *websocket.Conn, n int) {
			if n == 1 {
				return // close straight away: the link drops
			}
			<-ctx.Done()
		},
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	m, lines, stop := startMirror(t, srv, 300*time.Millisecond) // long enough to see the stale state
	defer stop()

	if snap := next(t, lines); snap.Type != "snapshot" {
		t.Fatalf("first line = %+v, want a snapshot", snap)
	}
	// After the drop the mirror is stale and still serves the last known states.
	waitFor(t, "stale after the drop", func() bool {
		_, stale, _ := m.Entities()
		return stale
	})
	if states, _, _ := m.Entities(); len(states) != 1 || states[0].State != "on" {
		t.Fatalf("while stale Entities = %+v, want the last known kitchen light on", states)
	}
	// Reconnect: a new snapshot line, and the mirror is no longer stale.
	snap := next(t, lines)
	if snap.Type != "snapshot" || len(snap.States) != 1 || snap.States[0].State != "off" {
		t.Fatalf("after reconnect line = %+v, want a snapshot with the kitchen light off", snap)
	}
	waitFor(t, "not stale after reconnect", func() bool {
		_, stale, _ := m.Entities()
		return !stale
	})
}
