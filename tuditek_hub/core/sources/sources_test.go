package sources

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

// cases.json is the shared suite every copy of the PC rules passes (contract/pc).
type suite struct {
	Queue []struct {
		Name   string          `json:"name"`
		Kind   string          `json:"kind"`
		Args   json.RawMessage `json:"args"`
		Expect *string         `json:"expect"`
	} `json:"queue"`
	Pending []struct {
		Name   string          `json:"name"`
		Rows   []row           `json:"rows"`
		Device string          `json:"device"`
		Now    int64           `json:"now"`
		Expect json.RawMessage `json:"expect"`
	} `json:"pending"`
	SourceCards []struct {
		Name   string          `json:"name"`
		Device string          `json:"device"`
		Now    int64           `json:"now"`
		Post   post            `json:"post"`
		Expect json.RawMessage `json:"expect"`
	} `json:"sourceCards"`
}

func loadSuite(t *testing.T) suite {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "contract", "pc", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s suite
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// same compares two JSON values by meaning: key order and spacing do not count.
func same(t *testing.T, name string, got any, want json.RawMessage) {
	t.Helper()
	gb, _ := json.Marshal(got)
	var g, w any
	json.Unmarshal(gb, &g)
	json.Unmarshal(want, &w)
	if list, ok := g.([]any); ok { // cards carry updatedAt; the cases leave it out
		for _, x := range list {
			if m, ok := x.(map[string]any); ok {
				delete(m, "updatedAt")
			}
		}
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("%s:\n got  %s\n want %s", name, gb, want)
	}
}

func TestQueueCases(t *testing.T) {
	for _, c := range loadSuite(t).Queue {
		err := queue(c.Kind, c.Args)
		switch {
		case c.Expect == nil && err != nil:
			t.Errorf("%s: want no refusal, got %q", c.Name, err)
		case c.Expect != nil && (err == nil || err.Error() != *c.Expect):
			t.Errorf("%s: want %q, got %v", c.Name, *c.Expect, err)
		}
	}
}

func TestPendingCases(t *testing.T) {
	for _, c := range loadSuite(t).Pending {
		out, expire := pendingPick(c.Rows, c.Device, c.Now)
		same(t, c.Name, map[string]any{"pending": out, "expire": expire}, c.Expect)
	}
}

func TestSourceCardsCases(t *testing.T) {
	for _, c := range loadSuite(t).SourceCards {
		same(t, c.Name, sourceCards(c.Device, c.Post, c.Now), c.Expect)
	}
}

// setup is a hub with the actions door, the PC module and the card registry on one mux, clock at t0.
func setup(t *testing.T, t0 time.Time) (*http.ServeMux, *cards.Registry, *feed.Feed, *Sources) {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	cr := cards.NewRegistry()
	f := feed.New(s, cr)
	reg := actions.NewRegistry()
	m := New(s, f)
	m.now = func() time.Time { return t0 }
	m.Register(reg, cr)
	mux := http.NewServeMux()
	actions.Routes(mux, s, reg)
	m.Routes(mux)
	return mux, cr, f, m
}

func call(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func TestVolumeIsHandedOutOnceAndRecorded(t *testing.T) {
	t0 := time.UnixMilli(1765900050000)
	mux, _, _, _ := setup(t, t0)
	call(mux, "GET", "/v1/actions/pending?device=pc", "") // VF19: the PC is there; an action for one that is not is refused

	// A phone sends pc.volume through the door: queued, not run here.
	body := `{"key":"k-1","kind":"pc.volume","args":{"device":"pc","mute":true},"issuedAt":` + strconv.FormatInt(time.Now().UnixMilli(), 10) + `,"device":"pc"}`
	if w := call(mux, "POST", "/v1/actions", body); !strings.Contains(w.Body.String(), `"done"`) {
		t.Fatalf("door: %s", w.Body)
	}
	// Desk-only kinds are refused by the door.
	if w := call(mux, "POST", "/v1/actions", `{"key":"k-2","kind":"pc.display","args":{"device":"pc"},"issuedAt":`+strconv.FormatInt(time.Now().UnixMilli(), 10)+`,"device":"pc"}`); !strings.Contains(w.Body.String(), "desk only") {
		t.Fatalf("display should be desk only: %s", w.Body)
	}

	// The PC asks: it gets the volume once.
	w := call(mux, "GET", "/v1/actions/pending?device=pc", "")
	var got []handout
	json.Unmarshal(w.Body.Bytes(), &got)
	if len(got) != 1 || got[0].Kind != "pc.volume" {
		t.Fatalf("first ask: %s", w.Body)
	}
	if w := call(mux, "GET", "/v1/actions/pending?device=pc", ""); strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("second ask should be empty: %s", w.Body)
	}

	// The result is recorded once; a second result is refused.
	path := "/v1/actions/pending/" + got[0].ID
	if w := call(mux, "POST", path, `{"status":"done","detail":""}`); w.Code != http.StatusNoContent {
		t.Fatalf("result: %d %s", w.Code, w.Body)
	}
	if w := call(mux, "POST", path, `{"status":"done","detail":""}`); w.Code != http.StatusConflict {
		t.Fatalf("second result: %d", w.Code)
	}
}

func TestFailedResultPostsLogCard(t *testing.T) {
	t0 := time.UnixMilli(1765900050000)
	mux, _, f, _ := setup(t, t0)
	call(mux, "GET", "/v1/actions/pending?device=pc", "") // VF19: the PC is there; an action for one that is not is refused
	call(mux, "POST", "/v1/actions", `{"key":"k-3","kind":"pc.pause","args":{"device":"pc","job":"render","id":"r-42"},"issuedAt":`+strconv.FormatInt(time.Now().UnixMilli(), 10)+`,"device":"pc"}`)
	w := call(mux, "GET", "/v1/actions/pending?device=pc", "")
	var got []handout
	json.Unmarshal(w.Body.Bytes(), &got)
	call(mux, "POST", "/v1/actions/pending/"+got[0].ID, `{"status":"failed","detail":"no such render"}`)
	snap, err := f.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(snap)
	if !strings.Contains(string(b), "PC: no such render") {
		t.Fatalf("log card missing: %s", b)
	}
}

func TestPostCardsAndOffline(t *testing.T) {
	t0 := time.UnixMilli(1765900030000)
	mux, cr, _, _ := setup(t, t0)
	good := `{"name":"PC","cards":[{"id":"renders","kind":"list","lane":"today","title":"Renders","items":[{"label":"Trailer cut.mp4","value":"42% · 3 min left"}]},{"id":"alarm","kind":"message","lane":"now","title":"Look at me"}]}`
	if w := call(mux, "POST", "/v1/sources/pc/cards", good); w.Code != http.StatusNoContent {
		t.Fatalf("post: %d %s", w.Code, w.Body)
	}
	if w := call(mux, "POST", "/v1/sources/pc/cards", `{"name":"PC","cards":[{"id":"x","kind":"nope","lane":"today"}]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad card should be refused: %d", w.Code)
	}
	live := cr.All(t0)
	if len(live) != 1 || live[0].ID != "src:pc:renders" || !live[0].Untrusted {
		t.Fatalf("fresh cards: %+v", live)
	}
	stale := cr.All(t0.Add(91 * time.Second))
	if len(stale) != 1 || stale[0].ID != "src:pc:offline" || stale[0].Body != "Last heard at "+t0.Format("15:04") {
		t.Fatalf("offline: %+v", stale)
	}
}
