package shadow

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/ha"
	"github.com/tudy/tuditek-hub/core/store"
)

func openStore(t *testing.T, name string) *store.Store {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestRefreshCopiesOnlyNewChanges(t *testing.T) {
	live, shadow := openStore(t, "live.db"), openStore(t, "shadow.db")
	live.Add([]store.Change{{Table: "tasks", ID: "a", UpdatedAt: 1, DeviceID: "d", Data: json.RawMessage(`{"id":"a"}`)}})
	c := New(live, shadow)

	if n, err := c.Refresh(); err != nil || n != 1 {
		t.Fatalf("first refresh: n=%d err=%v, want 1", n, err)
	}
	live.Add([]store.Change{{Table: "tasks", ID: "b", UpdatedAt: 2, DeviceID: "d", Data: json.RawMessage(`{"id":"b"}`)}})
	if n, _ := c.Refresh(); n != 1 {
		t.Fatalf("second refresh copied %d, want 1", n)
	}
	if n, _ := c.Refresh(); n != 0 {
		t.Fatalf("idle refresh copied %d, want 0", n)
	}
	cs, _, _ := shadow.Since(0)
	if len(cs) != 2 {
		t.Fatalf("shadow holds %d changes, want 2", len(cs))
	}
	// A restart copies everything again, and the store ignores what it already holds.
	if _, err := New(live, shadow).Refresh(); err != nil {
		t.Fatal(err)
	}
	if cs, _, _ := shadow.Since(0); len(cs) != 2 {
		t.Fatalf("after restart shadow holds %d changes, want 2", len(cs))
	}
}

// The things stay in the live store: the shadow's port reads them there.
func TestRefreshLeavesThingsOut(t *testing.T) {
	live, shadow := openStore(t, "live.db"), openStore(t, "shadow.db")
	for _, tbl := range []string{"things", "thing_places", "tasks"} {
		live.Add([]store.Change{{Table: tbl, ID: "a", UpdatedAt: 1, DeviceID: "hub", Data: json.RawMessage(`{"id":"a"}`)}})
	}
	if n, err := New(live, shadow).Refresh(); err != nil || n != 1 {
		t.Fatalf("copied %d, %v; want only the task", n, err)
	}
	if cs, _, _ := shadow.Since(0); len(cs) != 1 || cs[0].Table != "tasks" {
		t.Fatalf("shadow holds %v", cs)
	}
}

func TestShadowActionsNeverReachHA(t *testing.T) {
	var haHits atomic.Int32
	fakeHA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/services/") {
			haHits.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `[]`)
	}))
	t.Cleanup(fakeHA.Close)

	reg := actions.NewRegistry()
	ha.Register(reg, ha.New(fakeHA.URL, "token"))

	liveStore, shadowStore := openStore(t, "live.db"), openStore(t, "shadow.db")
	liveMux, shadowMux := http.NewServeMux(), http.NewServeMux()
	actions.Routes(liveMux, liveStore, reg)
	actions.Routes(shadowMux, shadowStore, reg.Shadow())
	liveSrv := httptest.NewServer(liveMux)
	t.Cleanup(liveSrv.Close)
	shadowSrv := httptest.NewServer(shadowMux)
	t.Cleanup(shadowSrv.Close)

	body := func(key string) string {
		return `{"key":"` + key + `","kind":"ha.service","issuedAt":` +
			itoa(time.Now().UnixMilli()) + `,"device":"d1","args":{"domain":"light","service":"turn_on","entityId":["light.lamp"]}}`
	}
	if got := post(t, liveSrv.URL, body("k-live")); got != "done" {
		t.Fatalf("live action status %q, want done", got)
	}
	if got := post(t, shadowSrv.URL, body("k-shadow")); got != "would have run" {
		t.Fatalf("shadow action status %q, want would have run", got)
	}
	if n := haHits.Load(); n != 1 {
		t.Fatalf("fake Home Assistant was called %d times, want 1 (the live hub only)", n)
	}

	// Reads still work on the shadow: the entity list comes from Home Assistant.
	res, err := http.Get(shadowSrv.URL + "/v1/actions/catalog")
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("shadow catalog: status %v err %v", res, err)
	}
	res.Body.Close()

	// The shadow's log says what it would have done.
	cs, _, _ := shadowStore.Since(0)
	logged := false
	for _, c := range cs {
		if c.Table == "action_log" && strings.Contains(string(c.Data), `"would have run"`) {
			logged = true
		}
	}
	if !logged {
		t.Fatal("shadow action_log has no \"would have run\" row")
	}
}

func post(t *testing.T, url, body string) string {
	t.Helper()
	res, err := http.Post(url+"/v1/actions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Status
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
