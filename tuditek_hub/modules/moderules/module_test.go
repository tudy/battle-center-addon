package moderules

import (
	"bytes"
	"encoding/json"
	"log"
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
	"github.com/tudy/tuditek-hub/core/ha"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/mode"
)

const contractDir = "../../contract/modes/"

// same compares two values by their JSON, so key order and whitespace do not matter.
func same(t *testing.T, name string, got, want any) {
	t.Helper()
	norm := func(v any) any {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var out any
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if g, w := norm(got), norm(want); !reflect.DeepEqual(g, w) {
		t.Fatalf("%s:\n got  %v\n want %v", name, g, w)
	}
}

func TestEmbeddedModesMatchContract(t *testing.T) {
	want, err := os.ReadFile(contractDir + "modes.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(modesJSON, want) {
		t.Fatal("modules/moderules/modes.json differs from contract/modes/modes.json; copy the contract file here")
	}
}

// TestContractCases runs every case of contract/modes/cases.json against this module's rules.
func TestContractCases(t *testing.T) {
	raw, err := os.ReadFile(contractDir + "cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Route []struct {
			Name, Mode, Lane, ID, Expect string
		}
		Changed []struct {
			Name   string
			Prev   *state
			Next   state
			Expect bool
		}
		Requests []struct {
			Name   string
			Mode   string
			SetAt  int64 `json:"setAt"`
			Expect []request
		}
		Rules []struct {
			Name   string
			Mode   string
			Since  int64
			Expect Rules
		}
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	for _, x := range c.Route {
		if got := route(x.Lane, x.ID, modes[x.Mode].Now); got != x.Expect {
			t.Errorf("%s: got %q, want %q", x.Name, got, x.Expect)
		}
	}
	for _, x := range c.Changed {
		if got := changed(x.Prev, x.Next); got != x.Expect {
			t.Errorf("%s: got %v, want %v", x.Name, got, x.Expect)
		}
	}
	for _, x := range c.Requests {
		same(t, x.Name, requests(x.Mode, x.SetAt), x.Expect)
	}
	for _, x := range c.Rules {
		same(t, x.Name, rules(x.Mode, x.Since), x.Expect)
	}
}

func TestRoutesPutNowInTodayOnlyWhenTheModeDoesNotKeepIt(t *testing.T) {
	if got := route(cards.LaneNow, "tasks:t1", modes["sleep"].Now); got != cards.LaneToday {
		t.Fatalf("sleep: %q", got)
	}
	if got := route(cards.LaneLog, "x", nil); got != cards.LaneLog {
		t.Fatalf("log moved: %q", got)
	}
}

// fakeHA counts the service calls it gets, on 127.0.0.1.
func fakeHA(t *testing.T) (*httptest.Server, *int) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/services/") {
			calls++
		}
		w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestSleepThroughTheDoorRunsItsThreeCallsOnce(t *testing.T) {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	srv, calls := fakeHA(t)

	f := feed.New(s, cards.NewRegistry())
	mux := http.NewServeMux()
	Routes(mux, s)
	reg := actions.NewRegistry()
	ha.Register(reg, ha.New(srv.URL, "test-token"))
	mode.Register(reg, s, f)
	door := actions.Routes(mux, s, reg)

	w := &watcher{s: s, d: door}
	w.tick() // the first look: home, no change
	if *calls != 0 {
		t.Fatalf("first look ran %d calls", *calls)
	}

	body := `{"key":"sleep-1","kind":"mode.set","args":{"mode":"sleep"},"issuedAt":` + itoa(nowMs()) + `,"device":"tab"}`
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/actions", strings.NewReader(body)))
	if !strings.Contains(rec.Body.String(), `"status":"done"`) {
		t.Fatalf("mode.set: %s", rec.Body.String())
	}

	w.tick()
	w.tick()
	if *calls != 3 {
		t.Fatalf("after sleep: %d calls, want 3", *calls)
	}
	restarted := &watcher{s: s, d: door}
	restarted.tick()
	restarted.tick()
	if *calls != 3 {
		t.Fatalf("after a restart: %d calls, want still 3", *calls)
	}
}

func TestSleepMovesANowCardToToday(t *testing.T) {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := feed.New(s, cards.NewRegistry())
	if err := f.Post(cards.Card{ID: "home:fight", Kind: cards.KindMessage, Lane: cards.LaneNow, Title: "Heat"}); err != nil {
		t.Fatal(err)
	}
	f.SetRoute(Route(s))
	if err := mode.Set(s, "sleep", nowMs(), "hub"); err != nil {
		t.Fatal(err)
	}
	snap, err := f.Snapshot()
	if err != nil || len(snap.Now) != 0 || len(snap.Today) != 1 || snap.Today[0].ID != "home:fight" {
		t.Fatalf("in sleep: %v now=%d today=%d", err, len(snap.Now), len(snap.Today))
	}
}

func nowMs() int64 { return time.Now().UnixMilli() }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// HM3b: stop ends the watcher before its store closes; no "database is closed" is logged after that.
func TestStopEndsTheWatcherBeforeItsStoreCloses(t *testing.T) {
	old := tickEvery
	tickEvery = 5 * time.Millisecond
	t.Cleanup(func() { tickEvery = old })
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	d := actions.Routes(http.NewServeMux(), s, actions.NewRegistry())
	stop := Watch(s, d, feed.New(s, cards.NewRegistry()))
	time.Sleep(50 * time.Millisecond) // the watcher is ticking and reading the store now
	stop()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	if buf.Len() != 0 {
		t.Fatalf("watcher logged after stop and store close:\n%s", buf.String())
	}
	stop() // a second stop is harmless
}
