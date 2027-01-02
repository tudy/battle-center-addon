package ha

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/store"
)

// fakeHA stands in for Home Assistant on 127.0.0.1: it records calls and serves two states.
type fakeHA struct {
	mu       sync.Mutex
	calls    []string // "METHOD path body"
	statesN  int
	token    string
	badToken bool
	areas    string // what /template answers
}

func (f *fakeHA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		http.Error(w, "unauthorized", 401)
		return
	}
	f.calls = append(f.calls, r.Method+" "+r.URL.Path+" "+string(body))
	switch r.URL.Path {
	case "/states":
		f.statesN++
		w.Write([]byte(`[
			{"entity_id":"light.kitchen","attributes":{"friendly_name":"Kitchen"}},
			{"entity_id":"lock.door","attributes":{"friendly_name":"Front door"}},
			{"entity_id":"light.bare","attributes":{}}
		]`))
	case "/template":
		w.Write([]byte(f.areas))
	default:
		w.Write([]byte(`[]`))
	}
}

func setup(t *testing.T) (*fakeHA, *Client, *actions.Registry, string) {
	t.Helper()
	f := &fakeHA{token: "tok"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := New(srv.URL, "tok")
	reg := actions.NewRegistry()
	Register(reg, c)
	return f, c, reg, srv.URL
}

// door serves the hub's action door on a fresh store, as cmd/hub does.
func door(t *testing.T, reg *actions.Registry) *httptest.Server {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	mux := http.NewServeMux()
	actions.Routes(mux, s, reg)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestCallServiceSendsEntityAndData(t *testing.T) {
	f, c, _, _ := setup(t)
	if err := c.CallService("light", "turn_on", []string{"light.kitchen"}, json.RawMessage(`{"brightness":120}`)); err != nil {
		t.Fatal(err)
	}
	want := `POST /services/light/turn_on {"brightness":120,"entity_id":["light.kitchen"]}`
	if len(f.calls) != 1 || f.calls[0] != want {
		t.Fatalf("calls = %q, want %q", f.calls, want)
	}
}

func TestCallServiceNullDataDoesNotPanic(t *testing.T) {
	f, c, _, _ := setup(t)
	if err := c.CallService("scene", "turn_on", []string{"scene.movie"}, json.RawMessage(`null`)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.calls[0], `"entity_id":["scene.movie"]`) {
		t.Fatalf("call = %q", f.calls[0])
	}
}

func TestEntitiesKeepsAllowedDomainsAndCaches(t *testing.T) {
	f, c, _, _ := setup(t)
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }

	got, err := c.Entities()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].EntityID != "light.kitchen" || got[0].Name != "Kitchen" || got[1].Name != "light.bare" {
		t.Fatalf("entities = %+v", got)
	}
	for _, e := range got {
		if e.Domain == "lock" {
			t.Fatal("lock entity leaked into the catalog")
		}
	}
	if _, err := c.Entities(); err != nil || f.statesN != 1 {
		t.Fatalf("second read within 60 s should use the cache; /states hit %d times", f.statesN)
	}
	now = now.Add(61 * time.Second)
	if _, err := c.Entities(); err != nil || f.statesN != 2 {
		t.Fatalf("read after 60 s should refetch; /states hit %d times", f.statesN)
	}
}

// Audit routinez-019: the picker groups by room, and a Home Assistant that gives no rooms still gives its devices.
func TestEntitiesHaveTheirRoom(t *testing.T) {
	for areas, want := range map[string]string{`[["Kitchen",["light.kitchen","sensor.x"]],["Hall",[]]]`: "Kitchen", `no template here`: "", `{"a":1}`: "", `[[1,2],["Kitchen",["light.kitchen"]]]`: "Kitchen"} {
		f, c, _, _ := setup(t)
		f.areas = areas
		got, err := c.Entities()
		if err != nil || len(got) != 2 || got[0].Area != want || got[1].Area != "" {
			t.Errorf("areas %s: %+v %v, want %q for the first", areas, got, err, want)
		}
	}
}

func TestHaServiceThroughTheDoor(t *testing.T) {
	f, _, reg, _ := setup(t)
	srv := door(t, reg)
	now := time.Now().UnixMilli()

	post := func(body string) string {
		t.Helper()
		r, err := http.Post(srv.URL+"/v1/actions", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return string(b)
	}

	// allowed: a light turns on
	got := post(`{"key":"k1","kind":"ha.service","issuedAt":` + itoa(now) + `,"device":"tab",
		"args":{"domain":"light","service":"turn_on","entityId":["light.kitchen"],"data":{}}}`)
	if !strings.Contains(got, `"status":"done"`) {
		t.Fatalf("light result = %s", got)
	}
	// refused: lock domain never reaches Home Assistant
	got = post(`{"key":"k2","kind":"ha.service","issuedAt":` + itoa(now) + `,"device":"tab",
		"args":{"domain":"lock","service":"unlock","entityId":["lock.door"]}}`)
	if !strings.Contains(got, `"status":"refused"`) || !strings.Contains(got, "not allowed") {
		t.Fatalf("lock result = %s", got)
	}
	// refused: entity from another domain
	got = post(`{"key":"k3","kind":"ha.service","issuedAt":` + itoa(now) + `,"device":"tab",
		"args":{"domain":"light","service":"turn_on","entityId":["lock.door"]}}`)
	if !strings.Contains(got, `"status":"refused"`) {
		t.Fatalf("mismatch result = %s", got)
	}

	for _, call := range f.calls {
		if strings.Contains(call, "lock") {
			t.Fatalf("a lock call reached Home Assistant: %s", call)
		}
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls = %q, want only the light call", f.calls)
	}
}

func TestCatalogListsEntities(t *testing.T) {
	_, _, reg, _ := setup(t)
	srv := door(t, reg)
	r, err := http.Get(srv.URL + "/v1/actions/catalog")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var out struct {
		Kinds    []string `json:"kinds"`
		Entities []Entity `json:"entities"`
	}
	if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Kinds) != 1 || out.Kinds[0] != "ha.service" || len(out.Entities) != 2 {
		t.Fatalf("catalog = %+v", out)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
