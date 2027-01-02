package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
)

// haSocket is Home Assistant's websocket on 127.0.0.1, in the given time zone, with one lamp.
func haSocket(t *testing.T, zone string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		wsjson.Write(r.Context(), c, map[string]any{"type": "auth_required"})
		for {
			var in struct {
				ID   int
				Type string
			}
			if wsjson.Read(r.Context(), c, &in) != nil {
				return
			}
			if in.Type == "auth" {
				wsjson.Write(r.Context(), c, map[string]any{"type": "auth_ok"})
				continue
			}
			result := map[string]any{"get_config": map[string]any{"time_zone": zone},
				"get_states": []any{map[string]any{"entity_id": "light.a", "state": "on", "attributes": map[string]any{}}}}[in.Type]
			wsjson.Write(r.Context(), c, map[string]any{"id": in.ID, "type": "result", "success": true, "result": result})
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func soon(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("waited 5 s for " + what)
		}
	}
}

func testCfg(t *testing.T) cfg {
	data := t.TempDir()
	return cfg{
		Token: "setup-token", DB: filepath.Join(data, "sync.db"), Devices: filepath.Join(data, "devices.json"),
		People: filepath.Join(data, "people.json"), Backup: t.TempDir(), Key: filepath.Join(t.TempDir(), "hub.key"),
		ShadowPort: "8096", HAToken: "test", HAAPI: "http://127.0.0.1:1", HAWS: "ws://127.0.0.1:1",
	}
}

// hubserver-016: the hub starts again while Home Assistant is still down, and knows the home's time zone all the same.
func TestTheTimeZoneOutlivesARestart(t *testing.T) {
	c := testCfg(t)
	first := c
	first.HAWS = haSocket(t, "America/Toronto")
	h, err := newHub(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	over := make(chan struct{})
	go func() { h.mirror.Run(ctx); close(over) }()
	soon(t, "the time zone", func() bool {
		kept, err := h.live.States(zoneState)
		return err == nil && string(kept[""]) == "America/Toronto"
	})
	cancel()
	<-over
	h.Close()
	h.live.Close()

	h, err = newHub(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	if got := h.mirror.TimeZone().String(); got != "America/Toronto" {
		t.Errorf("after the restart: %s", got)
	}
}

// On its first start ever the hub has no zone to go by: the reminders wait, and a hub that stops meanwhile does stop.
func TestNothingRunsWithoutATimeZone(t *testing.T) {
	h, err := newHub(t.Context(), testCfg(t))
	if err != nil {
		t.Fatal(err)
	}
	if h.mirror.Zoned() {
		t.Error("a hub that never met Home Assistant says it knows the time zone")
	}
	closed := make(chan struct{})
	go func() { h.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the hub does not stop while it waits for a time zone")
	}
	if rows, err := h.live.Latest("thing_reminders"); err != nil || len(rows) != 0 {
		t.Errorf("the morning ran with no time zone: %v %v", rows, err)
	}
	h.live.Close()
}

// hubserver-022: the practice copy rests until somebody asks its port, holds the live rows then, and rests again after a day.
func TestThePracticeCopyRestsUntilAsked(t *testing.T) {
	c := testCfg(t)
	c.HAWS = haSocket(t, "America/Toronto")
	h, err := newHub(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	go h.mirror.Run(t.Context())
	soon(t, "the house", func() bool { _, stale, _ := h.mirror.Entities(); return !stale })
	ask := func(on http.Handler, method, path, body string) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer setup-token")
		w := httptest.NewRecorder()
		on.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	ask(h.handler, "POST", "/v1/changes", `{"changes":[{"table":"tasks","id":"k","updatedAt":1,"deviceId":"d","data":{"id":"k","title":"Vacuum the rug","done":false}}]}`)
	h.shadow.daily()
	if h.shadow.up != nil || len(h.shadow.house.subs) != 0 {
		t.Fatal("the copy works with nobody there")
	}
	now := time.Now()
	h.shadow.now = func() time.Time { return now }
	for round := range 2 {
		if got := ask(h.shadowHandler, "GET", "/v1/tasks", ""); !strings.Contains(got, "Vacuum the rug") {
			t.Errorf("round %d: %s", round, got)
		}
		if got := ask(h.shadowHandler, "GET", "/v1/home", ""); !strings.Contains(got, `"stale":false`) {
			t.Errorf("round %d, the house: %s", round, got)
		}
		heard := len(h.shadow.house.subs)
		if heard == 0 {
			t.Error("the copy does not hear the house")
		}
		now = now.Add(23 * time.Hour)
		if h.shadow.rest(); h.shadow.up == nil {
			t.Fatal("rests before a day is over")
		}
		ask(h.shadowHandler, "GET", "/v1/tasks", "")
		now = now.Add(23 * time.Hour)
		if h.shadow.rest(); h.shadow.up == nil {
			t.Fatal("a request did not keep it up")
		}
		now = now.Add(time.Hour)
		if h.shadow.rest(); h.shadow.up != nil || len(h.shadow.house.subs) != 0 {
			t.Fatal("still up a day after the last request")
		}
		s := "on"
		h.shadow.house.line(mirror.Line{Type: "state", EntityID: "light.a", State: &s}) // nobody listens, nothing breaks
	}
}
