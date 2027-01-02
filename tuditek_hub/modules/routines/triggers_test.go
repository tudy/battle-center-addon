package routines

import (
	"bufio"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/tasks"
)

// loadTriggerCases reads the one ```json block of the contract page, the cases every copy of a rule runs.
func loadTriggerCases(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	b, err := os.ReadFile("../../contract/routines/triggers.md")
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(b), "```json\n")
	block, _, ok2 := strings.Cut(after, "```")
	if !ok || !ok2 {
		t.Fatal("triggers.md has no ```json cases block")
	}
	var c map[string]json.RawMessage
	if err := json.Unmarshal([]byte(block), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func each[T any](t *testing.T, cases map[string]json.RawMessage, name string, f func(T)) {
	t.Helper()
	var list []T
	if err := json.Unmarshal(cases[name], &list); err != nil || len(list) == 0 {
		t.Fatalf("%s cases: %v (count %d)", name, err, len(list))
	}
	for _, c := range list {
		f(c)
	}
}

func TestTriggerCases(t *testing.T) {
	cs := loadTriggerCases(t)
	each(t, cs, "validStart", func(c struct {
		Row  Start
		Want string
	}) {
		if got := ValidStart(c.Row); got != c.Want {
			t.Errorf("validStart %s: got %q, want %q", c.Row.ID, got, c.Want)
		}
	})
	each(t, cs, "fires", func(c struct {
		Name   string
		Start  Start
		Change struct {
			EntityID, From, To string
			At                 int64
		}
		LastFiredAt int64
		Want        bool
	}) {
		ch := Change{EntityID: c.Change.EntityID, From: c.Change.From, To: c.Change.To, At: c.Change.At}
		if got := Fires(c.Start, ch, c.LastFiredAt); got != c.Want {
			t.Errorf("fires %q: got %v, want %v", c.Name, got, c.Want)
		}
	})
	each(t, cs, "decide", func(c struct {
		Name          string
		Routine       Routine
		CalendarState string
		Running       bool
		Want          string
	}) {
		if got := Decide(c.Routine, c.CalendarState, c.Running); got != c.Want {
			t.Errorf("decide %q: got %q, want %q", c.Name, got, c.Want)
		}
	})
	each(t, cs, "validStep", func(c struct {
		Step Step
		Want string
	}) {
		if got := ValidStep(c.Step); got != c.Want {
			t.Errorf("validStep %+v: got %q, want %q", c.Step, got, c.Want)
		}
	})
	each(t, cs, "validOptions", func(c struct {
		Routine Routine
		Want    string
	}) {
		if got := ValidOptions(c.Routine); got != c.Want {
			t.Errorf("validOptions %+v: got %q, want %q", c.Routine, got, c.Want)
		}
	})
	each(t, cs, "tell", func(c struct {
		Routine Routine
		Text    string
		Want    json.RawMessage
	}) {
		alert, reqs := Tell(c.Routine, c.Text)
		b, _ := json.Marshal(map[string]any{"alert": alert, "requests": reqs})
		var got, want any
		json.Unmarshal(b, &got)
		json.Unmarshal(c.Want, &want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("tell: got %s, want %s", b, c.Want)
		}
	})
}

// rig is a hub in a temp folder: a store, the door with a fake ha.service that records every call, a feed.
type rig struct {
	s     *store.Store
	f     *feed.Feed
	tr    *Triggers
	mu    sync.Mutex
	calls []string
	down  bool // the house answers every call with an error
	mute  bool // the house takes a call and never answers
}

func newRig(t *testing.T) *rig {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r := &rig{s: s, f: feed.New(s, cards.NewRegistry())}
	reg := actions.NewRegistry()
	reg.Register("ha.service", "hub", true, func(args json.RawMessage) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.down {
			return errors.New("no answer")
		}
		r.calls = append(r.calls, string(args))
		if r.mute {
			return actions.ErrNoAnswer
		}
		return nil
	})
	tasks.Register(reg, s)
	door := actions.Routes(http.NewServeMux(), s, reg)
	p := NewPlayer(s, door, r.f, nil, func() *time.Location { return time.UTC })
	p.Register(reg)
	r.tr = NewTriggers(p)
	return r
}

func (r *rig) put(t *testing.T, table, id string, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	if _, err := r.s.Add([]store.Change{{Table: table, ID: id, UpdatedAt: 1, DeviceID: "t", Data: b}}); err != nil {
		t.Fatal(err)
	}
}

// replay feeds a recorded day (testdata/day.jsonl, the house recording's lines) to the runner.
func replayDay(t *testing.T, tr *Triggers) {
	t.Helper()
	f, err := os.Open("testdata/day.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var in struct {
			Type     string
			T        int64
			EntityID string
			State    *string
			States   []mirror.Entity
		}
		if err := json.Unmarshal(sc.Bytes(), &in); err != nil {
			t.Fatal(err)
		}
		tr.Line(mirror.Line{Type: in.Type, T: in.T, EntityID: in.EntityID, State: in.State, States: in.States})
	}
}

func (r *rig) seed(t *testing.T) {
	step := func(id, rt string) {
		r.put(t, "steps", id, map[string]any{"id": id, "routineId": rt, "order": 1, "name": "Go", "seconds": 60,
			"actions": []any{map[string]any{"phase": "start", "kind": "ha.service", "args": map[string]any{"domain": "light", "service": "turn_on", "entityId": []string{"light.hall"}, "data": map[string]any{}}}}})
	}
	r.put(t, "routines", "arrive", map[string]any{"id": "arrive", "name": "Welcome", "start": "auto"})
	r.put(t, "routines", "leave", map[string]any{"id": "leave", "name": "Leaving", "start": "auto"})
	r.put(t, "routines", "sunset", map[string]any{"id": "sunset", "name": "Evening"})
	r.put(t, "routines", "washer", map[string]any{"id": "washer", "name": "Laundry", "start": "auto", "skipCalendar": "calendar.holidays"})
	for _, id := range []string{"arrive", "leave", "sunset", "washer"} {
		step("s-"+id, id)
	}
	r.put(t, "routine_starts", "a", Start{ID: "a", RoutineID: "arrive", Kind: "arrive", Args: map[string]string{"person": "person.tudy"}})
	r.put(t, "routine_starts", "l", Start{ID: "l", RoutineID: "leave", Kind: "leave", Args: map[string]string{"person": "person.tudy"}})
	r.put(t, "routine_starts", "s", Start{ID: "s", RoutineID: "sunset", Kind: "sun", Args: map[string]string{"event": "sunset"}})
	r.put(t, "routine_starts", "w", Start{ID: "w", RoutineID: "washer", Kind: "entity", Args: map[string]string{"entityId": "binary_sensor.washer", "to": "off"}})
}

// The recorded day: each trigger fires once per change, flapping, restarts and attribute lines start nothing,
// the holiday calendar skips, and a run in progress makes the next start wait. Nothing real is touched.
func TestReplayDay(t *testing.T) {
	r := newRig(t)
	r.seed(t)
	replayDay(t, r.tr)

	runs, err := load[Run](r.s, "runs")
	if err != nil {
		t.Fatal(err)
	}
	// leave 08:00 runs; the washer at 10:00 is busy (leave's run is still current), so it does not start;
	// at 13:00 the calendar says holiday -> skip. Sunset and arrive find it running.
	got := map[string]int{}
	for _, run := range runs {
		got[run.RoutineID]++
		if run.Device != "hub" || run.CurrentStepID == nil {
			t.Errorf("run %+v: want device hub and a first step", run)
		}
	}
	if !reflect.DeepEqual(got, map[string]int{"leave": 1}) {
		t.Errorf("runs by routine = %v, want only leave once (the rest are busy, skipped or asking)", got)
	}
	snap, err := r.f.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	for _, c := range append(append([]cards.Card{}, snap.Now...), snap.Today...) {
		titles[c.Title] = c.Lane
	}
	// Everything after the leave run at 08:00 finds it still running, except the 13:00 washer on a holiday (skip wins).
	for title, lane := range map[string]string{
		"Leaving started":                            cards.LaneToday,
		"Laundry skipped: holiday":                   cards.LaneToday,
		"Evening didn't start: a routine is running": cards.LaneToday,
		"Welcome didn't start: a routine is running": cards.LaneToday,
	} {
		if titles[title] != lane {
			t.Errorf("card %q in lane %q, want %q (have %v)", title, titles[title], lane, titles)
		}
	}
	if len(r.calls) != 1 || !strings.Contains(r.calls[0], "light.hall") {
		t.Errorf("door calls = %v, want one light.turn_on for the leave run", r.calls)
	}
}

func TestSkipOnHolidayAndAskTimeout(t *testing.T) {
	r := newRig(t)
	r.seed(t)
	state := func(id, to string, at int64) {
		r.tr.Line(mirror.Line{Type: "state", T: at, EntityID: id, State: &to})
	}
	r.tr.Line(mirror.Line{Type: "snapshot", T: 1, States: []mirror.Entity{{EntityID: "binary_sensor.washer", State: "on"}, {EntityID: "calendar.holidays", State: "on"}, {EntityID: "sun.sun", State: "above_horizon"}}})
	state("binary_sensor.washer", "off", 1000)
	state("sun.sun", "below_horizon", 2000)
	snap, _ := r.f.Snapshot()
	var skipped, asked bool
	for _, c := range append(append([]cards.Card{}, snap.Now...), snap.Today...) {
		skipped = skipped || c.Title == "Laundry skipped: holiday" && len(c.Alert) == 0
		asked = asked || c.Title == "Start Evening?" && reflect.DeepEqual(c.Alert, []string{"phone"}) && len(c.Actions) == 2
	}
	if !skipped || !asked {
		t.Fatalf("skipped=%v asked=%v, want both", skipped, asked)
	}
	if runs, _ := load[Run](r.s, "runs"); len(runs) != 0 {
		t.Errorf("runs = %v, want none (holiday skip, ask waits)", runs)
	}
	r.tr.Line(mirror.Line{Type: "tick", T: 2000 + askKeepMs})
	snap, _ = r.f.Snapshot()
	for _, c := range snap.Now {
		if c.Title == "Start Evening?" {
			t.Errorf("ask card still showing after 30 minutes")
		}
	}
}
