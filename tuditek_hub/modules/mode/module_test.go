package mode

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

func setup(t *testing.T) (*store.Store, *feed.Feed, *http.ServeMux, *actions.Registry) {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := feed.New(s, cards.NewRegistry())
	mux := http.NewServeMux()
	feed.Routes(mux, f)
	Routes(mux, s)
	reg := actions.NewRegistry()
	actions.Routes(mux, s, reg)
	Register(reg, s, f)
	return s, f, mux, reg
}

func TestDefaultIsHomeAndSetRefusesUnknown(t *testing.T) {
	s, _, _, _ := setup(t)
	if m, at, err := Current(s); err != nil || m != Default || at != 0 {
		t.Fatalf("default: %q %d %v", m, at, err)
	}
	if err := Set(s, "party", 1, "hub"); err == nil {
		t.Fatal("unknown mode was accepted")
	}
}

func TestSetTwiceInOneMillisecondKeepsLatest(t *testing.T) {
	s, _, _, _ := setup(t)
	if err := Set(s, "away", 1000, "hub"); err != nil {
		t.Fatal(err)
	}
	if err := Set(s, "sleep", 1000, "hub"); err != nil {
		t.Fatal(err)
	}
	if m, _, _ := Current(s); m != "sleep" {
		t.Fatalf("want sleep, got %q", m)
	}
}

func TestSourceShowsModeWithFiveActions(t *testing.T) {
	s, _, _, _ := setup(t)
	if err := Set(s, "focus", 5000, "hub"); err != nil {
		t.Fatal(err)
	}
	cs := Source(s)(time.Now())
	if len(cs) != 1 || cs[0].Kind != cards.KindControl || cs[0].Lane != cards.LaneToday {
		t.Fatalf("card: %+v", cs)
	}
	if cs[0].Items[0].Value != "Focus" || len(cs[0].Actions) != 5 {
		t.Fatalf("card items/actions: %+v", cs[0])
	}
	if err := cs[0].Check(); err != nil {
		t.Fatal(err)
	}
}

func TestMode_SetThroughDoorPostsLogOnlyOnChange(t *testing.T) {
	s, f, mux, _ := setup(t)
	post := func(key, mode string) string {
		args, _ := json.Marshal(map[string]string{"mode": mode})
		body, _ := json.Marshal(map[string]any{"key": key, "kind": "mode.set", "args": json.RawMessage(args),
			"issuedAt": time.Now().UnixMilli(), "device": "tab"})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/actions", strings.NewReader(string(body))))
		return rec.Body.String()
	}
	if got := post("k1", "away"); !strings.Contains(got, `"status":"done"`) {
		t.Fatalf("away: %s", got)
	}
	if got := post("k2", "away"); !strings.Contains(got, `"status":"done"`) {
		t.Fatalf("away again: %s", got)
	}
	if m, _, _ := Current(s); m != "away" {
		t.Fatalf("mode: %q", m)
	}
	snap, err := f.Snapshot()
	if err != nil || len(snap.Log) != 1 || snap.Log[0].Title != "Mode set to Away" {
		t.Fatalf("log after one real change: %v %+v", err, snap.Log)
	}
	if got := post("k3", "party"); !strings.Contains(got, "refused") {
		t.Fatalf("unknown mode should be refused: %s", got)
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/mode", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"mode":"away"`) {
		t.Fatalf("GET /v1/mode: %d %s", rec.Code, rec.Body.String())
	}
}
