package things

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

// wantCard is a card as cases.json names it: its buttons by name, "See it" as open.
type wantCard struct {
	ID, Title, Body, Open string
	Actions               []string
}

func asWant(cs []cards.Card) []wantCard {
	out := []wantCard{}
	for _, c := range cs {
		w := wantCard{ID: c.ID, Title: c.Title, Body: c.Body, Actions: []string{}}
		for _, a := range c.Actions {
			if a.Kind == "open" {
				var x struct{ Screen string }
				_ = json.Unmarshal(a.Args, &x)
				w.Open = x.Screen
			} else {
				w.Actions = append(w.Actions, strings.TrimPrefix(a.Kind, "things."))
			}
		}
		out = append(out, w)
	}
	return out
}

func TestReminderCases(t *testing.T) {
	var cases []struct {
		Name   string
		Things []json.RawMessage
		Days   []struct {
			Day     string
			Things  []json.RawMessage
			Morning bool
			Buzz    bool
			Later   string
			Cards   []wantCard
		}
	}
	if err := json.Unmarshal(readCases(t)["reminders"], &cases); err != nil || len(cases) == 0 {
		t.Fatalf("%d cases, %v", len(cases), err)
	}
	all := func(raw []json.RawMessage) (out []Thing) {
		for _, x := range raw {
			out = append(out, full(t, x))
		}
		return out
	}
	for _, c := range cases {
		things, state := all(c.Things), map[string]Told{}
		for i, d := range c.Days {
			if d.Things != nil {
				things = all(d.Things)
			}
			if d.Morning {
				var buzz bool
				if buzz, state = Morning(things, state, d.Day); buzz != d.Buzz {
					t.Errorf("%s, step %d: buzz %v", c.Name, i+1, buzz)
				}
			}
			if d.Later != "" {
				state = Later(state, d.Later, d.Day)
			}
			if got := asWant(Cards(things, state, d.Day)); !reflect.DeepEqual(got, d.Cards) {
				t.Errorf("%s, step %d: got %+v, want %+v", c.Name, i+1, got, d.Cards)
			}
		}
	}
}

func TestNineAtCases(t *testing.T) {
	var cases []struct{ Name, Day, Zone, Expect string }
	if err := json.Unmarshal(readCases(t)["nineAt"], &cases); err != nil || len(cases) == 0 {
		t.Fatalf("%d cases, %v", len(cases), err)
	}
	for _, c := range cases {
		zone, err := time.LoadLocation(c.Zone)
		if err != nil {
			t.Fatal(err)
		}
		if got := NineAt(c.Day, zone).UTC().Format("2006-01-02T15:04:05.000Z"); got != c.Expect {
			t.Errorf("%s: got %s, want %s", c.Name, got, c.Expect)
		}
	}
}

// The run over a real store: one morning, two feeds, buttons that hold across a restart, a removed thing and Undo.
func TestRemind(t *testing.T) {
	dir := t.TempDir()
	open := func() *store.Store {
		s, err := store.OpenStore(filepath.Join(dir, "sync.db"))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	ss, err := store.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	live, shadow := feed.New(s, cards.NewRegistry()), feed.New(ss, cards.NewRegistry())
	now := time.Date(2027, 1, 10, 8, 59, 0, 0, time.UTC)
	start := func() *Module {
		m := New(s, filepath.Join(dir, "files"))
		m.now = func() int64 { return now.UnixMilli() }
		m.zone, m.feeds = func() *time.Location { return time.UTC }, []*feed.Feed{live, shadow}
		return m
	}
	m := start()
	house := Caller{Key: "device", People: 1}
	who := Caller{Key: "setup"}
	var door http.Handler
	wire := func() {
		reg, mux := actions.NewRegistry(), http.NewServeMux()
		m.Register(reg)
		actions.Routes(mux, s, reg)
		Routes(mux, m, func(*http.Request) Caller { return who })
		door = m.Door(func(*http.Request) Caller { return who }, mux, mux)
	}
	wire()
	call := func(method, path, body string) (int, string) {
		w := httptest.NewRecorder()
		door.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w.Code, w.Body.String()
	}
	taps := 0
	tap := func(kind, args string) (int, string) {
		taps++
		b, _ := json.Marshal(map[string]any{"key": kind + strings.Repeat("k", taps), "kind": kind,
			"args": json.RawMessage(args), "issuedAt": time.Now().UnixMilli(), "device": "phone"})
		return call("POST", "/v1/actions", string(b))
	}
	shown := func() []string {
		t.Helper()
		var got [2][]string
		for i, f := range []*feed.Feed{live, shadow} {
			snap, err := f.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			got[i] = []string{}
			for _, c := range snap.Now {
				if !c.Untrusted {
					t.Errorf("%s is not marked untrusted", c.ID)
				}
				got[i] = append(got[i], c.Title)
			}
		}
		if !reflect.DeepEqual(got[0], got[1]) {
			t.Errorf("the feeds differ: %v", got)
		}
		return got[0]
	}
	want := func(step string, titles ...string) {
		t.Helper()
		if got := shown(); !reflect.DeepEqual(got, append([]string{}, titles...)) {
			t.Errorf("%s: %v, want %v", step, got, titles)
		}
	}
	tick := func() {
		t.Helper()
		if err := m.tick(); err != nil {
			t.Fatal(err)
		}
	}
	if code, body := call("PUT", "/v1/things/v", `{"name":"Vacuum","price":5,"jobs":[{"id":"j","name":"Filter","next":"2027-01-10","every":1}]}`); code != 201 {
		t.Fatal(code, body)
	}
	tick()
	want("before nine")
	now = now.Add(time.Minute)
	tick()
	want("at nine", "Filter")

	call("PATCH", "/v1/things/v", `{"v":1,"set":{"removed":true}}`)
	want("removed")
	call("PATCH", "/v1/things/v", `{"v":2,"set":{"removed":false}}`)
	want("undone", "Filter")

	who = house
	if code, _ := tap("things.done", `{"thing":"v","job":"j","due":"2027-01-10"}`); code != 403 {
		t.Error("house device:", code)
	}
	who = Caller{Key: "setup"}
	if code, body := tap("things.later", `{"key":"job:v:j:2027-01-10"}`); code != 200 || !strings.Contains(body, `"done"`) {
		t.Fatal(code, body)
	}
	want("in a week")
	s.Close()
	s = open()
	defer func() { s.Close() }()
	live = feed.New(s, cards.NewRegistry())
	m = start()
	wire()
	tick()
	want("after a restart")
	now = now.AddDate(0, 0, 7)
	tick()
	want("a week on", "Filter")
	if code, body := tap("things.done", `{"thing":"v","job":"j","due":"2027-01-10"}`); code != 200 || !strings.Contains(body, `"done"`) {
		t.Fatal(code, body)
	}
	want("done")
	if _, body := call("GET", "/v1/things", ""); !strings.Contains(body, `"next":"2027-02-10"`) {
		t.Error("the job did not move:", body)
	}
}
