package mirror

import (
	"context"
	"testing"
	"time"
)

// hubserver-016: before Home Assistant named the time zone no tick goes out, so nothing starts at UTC's idea of the time.
func TestNoTickBeforeTheTimeZone(t *testing.T) {
	m := New("ws://127.0.0.1:1", "test-token")
	m.every = time.Millisecond
	m.backoff = func(int) time.Duration { return time.Hour }
	lines := make(chan Line, 100)
	m.Subscribe(func(l Line) {
		select {
		case lines <- l:
		default:
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go m.Run(ctx)
	select {
	case l := <-lines:
		t.Fatalf("a %s at %s with no time zone", l.Type, l.Local)
	case <-time.After(50 * time.Millisecond):
	}
	// The zone of the last run is enough: Home Assistant may be down for hours.
	if err := m.SetTimeZone("nowhere/at all"); err == nil || m.Zoned() {
		t.Error("a zone nobody knows was taken")
	}
	if err := m.SetTimeZone("America/Toronto"); err != nil {
		t.Fatal(err)
	}
	if l := next(t, lines); l.Type != "tick" || l.Local != time.UnixMilli(l.T).In(m.TimeZone()).Format("15:04") || m.TimeZone().String() != "America/Toronto" {
		t.Errorf("%+v in %s", l, m.TimeZone())
	}
}
