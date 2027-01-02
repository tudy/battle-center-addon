package moderules

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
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

// told is what the hub adds to a request; the list itself is modes.json's.
type told struct {
	Key  string   `json:"key"`
	Kind string   `json:"kind"`
	At   int64    `json:"at,omitempty"`
	By   string   `json:"by,omitempty"`
	Keep []string `json:"keep,omitempty"`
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
			Name string
			Row  struct {
				mode.Row
				At int64 `json:"at"`
			}
			Expect []told
		}
		Ended []struct {
			Name, Mode, Local string
			SetAt             int64 `json:"setAt"`
			T                 int64
			Expect            bool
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
		x.Row.Row.At = x.Row.At
		got := []told{}
		for _, r := range requests(x.Row.Row) {
			var a told
			if err := json.Unmarshal(r.Args, &a); err != nil {
				t.Fatal(err)
			}
			if r.IssuedAt != x.Row.At || r.Device != "hub" {
				t.Errorf("%s: %+v", x.Name, r)
			}
			a.Key, a.Kind = r.Key, r.Kind
			got = append(got, a)
		}
		same(t, x.Name, got, x.Expect)
	}
	for _, x := range c.Ended {
		if got := ended(x.Mode, x.SetAt, x.T, x.Local); got != x.Expect {
			t.Errorf("%s: got %v, want %v", x.Name, got, x.Expect)
		}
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
