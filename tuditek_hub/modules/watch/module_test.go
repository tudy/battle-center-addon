package watch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/routines"
)

const base = int64(1_000_000) // the run starts here; case times are offsets from it

func open(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// seed writes a two-step routine (s1, s2 of 60 s each) and one run that started at base, on step s1.
func seed(t *testing.T, s *store.Store) { seedRunAt(t, s, base) }

// seedRunAt is seed with the run started at start (epoch ms). The door reads the real clock, so the action
// tests start the run at the real time to keep it inside the six-hour window.
func seedRunAt(t *testing.T, s *store.Store, start int64) {
	t.Helper()
	var cs []store.Change
	add := func(tbl, id string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		cs = append(cs, store.Change{Table: tbl, ID: id, UpdatedAt: base, DeviceID: "test", Data: b})
	}
	add("routines", "shower", routines.Routine{ID: "shower", Name: "Shower", Color: "teal", Mode: "any", Owner: "tudy"})
	add("steps", "s1", routines.Step{ID: "s1", RoutineID: "shower", Order: 0, Name: "Rinse", Seconds: 60, MinSeconds: 60,
		Actions: []routines.Action{{Phase: "start", Kind: "lights.off", Args: json.RawMessage(`{"room":"bathroom"}`)}}})
	add("steps", "s2", routines.Step{ID: "s2", RoutineID: "shower", Order: 1, Name: "Soap", Seconds: 60, MinSeconds: 60,
		Actions: []routines.Action{{Phase: "end", Kind: "lights.off"}}})
	cur := "s1"
	add("runs", "run1", routines.Run{ID: "run1", RoutineID: "shower", Date: "2026-12-16", StartedAt: start, Device: "test",
		CurrentStepID: &cur, StepStartedAt: start})
	if _, err := s.Add(cs); err != nil {
		t.Fatal(err)
	}
}

// rig mounts the watch routes on a mux with a door that runs one home action kind.
func rig(t *testing.T, s *store.Store, now time.Time) *http.ServeMux {
	t.Helper()
	return rigCounting(t, s, now, new(int))
}

// rigCounting is rig, and counts each run of lights.off in calls (the one call to Home Assistant, stood in for).
func rigCounting(t *testing.T, s *store.Store, now time.Time, calls *int) *http.ServeMux {
	t.Helper()
	reg := actions.NewRegistry()
	reg.Register("lights.off", "hub", true, func(json.RawMessage) error { *calls++; return nil })
	mux := http.NewServeMux()
	door := actions.Routes(mux, s, reg)
	fd := feed.New(s, cards.NewRegistry())
	mount(mux, &mod{s: s, door: door, fd: fd, now: func() time.Time { return now }})
	return mux
}

func post(t *testing.T, mux *http.ServeMux, path string, body any) map[string]string {
	t.Helper()
	b, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b)))
	if rec.Code != 200 {
		t.Fatalf("POST %s: %d %s", path, rec.Code, rec.Body.String())
	}
	var out map[string]string
	json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

// TestPressCases runs every "presses" case of contract/watch/cases.json through POST /v1/watch/press. An "ok"
// press applied, a "duplicate" was acked with no effect, anything else was ignored.
func TestPressCases(t *testing.T) {
	raw, err := os.ReadFile("../../contract/watch/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Presses []struct {
			Name     string `json:"name"`
			Messages []struct {
				ID     string `json:"id"`
				At     int64  `json:"at"`
				Kind   string `json:"kind"`
				StepID string `json:"stepId"`
			} `json:"messages"`
			Expect struct {
				Applied []string `json:"applied"`
				Ignored []string `json:"ignored"`
			} `json:"expect"`
		} `json:"presses"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	for _, tc := range c.Presses {
		t.Run(tc.Name, func(t *testing.T) {
			s := open(t)
			seed(t, s)
			mux := rig(t, s, time.UnixMilli(base+10_000))
			var applied, ignored []string
			for _, m := range tc.Messages {
				got := post(t, mux, "/v1/watch/press", Press{ID: m.ID, At: base + m.At, Kind: m.Kind, StepID: m.StepID})
				switch got["status"] {
				case "ok":
					applied = append(applied, m.ID)
				case "duplicate":
				default:
					ignored = append(ignored, m.ID)
				}
			}
			sort.Strings(applied)
			sort.Strings(ignored)
			want, wantIgn := append([]string{}, tc.Expect.Applied...), append([]string{}, tc.Expect.Ignored...)
			sort.Strings(want)
			sort.Strings(wantIgn)
			if !equal(applied, want) || !equal(ignored, wantIgn) {
				t.Fatalf("applied %v ignored %v; want applied %v ignored %v", applied, ignored, want, wantIgn)
			}
		})
	}
}

// TestHomeActionExpiry checks the door's two-minute rule through POST /v1/watch/press, away from the exact edge
// (the exact 120000 ms case is in check.mjs, which pins the clock).
func TestHomeActionExpiry(t *testing.T) {
	s := open(t)
	now := time.Now()
	seedRunAt(t, s, now.Add(-10*time.Second).UnixMilli())
	mux := rig(t, s, now)
	if got := post(t, mux, "/v1/watch/press", Press{ID: "a1", At: now.Add(-time.Minute).UnixMilli(), Kind: "action", ActionID: "s1:0"}); got["status"] != "done" {
		t.Fatalf("fresh action: %v", got)
	}
	if got := post(t, mux, "/v1/watch/press", Press{ID: "a2", At: now.Add(-3 * time.Minute).UnixMilli(), Kind: "action", ActionID: "s2:0"}); got["status"] != "stale" {
		t.Fatalf("old action: %v", got)
	}
}

// TestActionPressRunsStepAction: an action press runs the step's own action once; the same press id again is a
// duplicate; an index the step does not have is refused and runs nothing.
func TestActionPressRunsStepAction(t *testing.T) {
	s := open(t)
	now := time.Now()
	seedRunAt(t, s, now.Add(-10*time.Second).UnixMilli())
	calls := 0
	mux := rigCounting(t, s, now, &calls)
	press := func(id, actionID string) string {
		return post(t, mux, "/v1/watch/press", Press{ID: id, At: time.Now().UnixMilli(), Kind: "action", ActionID: actionID})["status"]
	}
	if got := press("ac1", "s1:0"); got != "done" || calls != 1 {
		t.Fatalf("step action: %s, calls %d", got, calls)
	}
	if got := press("ac1", "s1:0"); got != "duplicate" || calls != 1 {
		t.Fatalf("same press id again: %s, calls %d", got, calls)
	}
	if got := press("ac2", "s1:9"); got != "refused" || calls != 1 {
		t.Fatalf("index 9: %s, calls %d", got, calls)
	}
	if got := press("ac3", "nope:0"); got != "refused" || calls != 1 {
		t.Fatalf("unknown step: %s, calls %d", got, calls)
	}
}

// TestSnapshot checks the running routine: its current step, its clock and its steps on the routine's clock.
func TestSnapshot(t *testing.T) {
	s := open(t)
	seed(t, s)
	mux := rig(t, s, time.UnixMilli(base+20_000))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/watch", nil))
	var snap struct {
		Routine struct {
			Running bool `json:"running"`
			Steps   []struct {
				ID           string `json:"id"`
				StartSeconds int    `json:"startSeconds"`
			} `json:"steps"`
		} `json:"routine"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if !snap.Routine.Running || len(snap.Routine.Steps) != 2 || snap.Routine.Steps[1].StartSeconds != 60 {
		t.Fatalf("snapshot routine: %s", rec.Body.String())
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// atMinute is today at the given minute after local midnight, the clock the schedule cases are read on.
func atMinute(min int) time.Time {
	n := time.Now()
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, n.Location()).Add(time.Duration(min) * time.Minute)
}

// TestDueSoonCases runs the "dueSoon" cases of contract/watch/cases.json through nextStart and dueSoon.
func TestDueSoonCases(t *testing.T) {
	raw, err := os.ReadFile("../../contract/watch/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		DueSoon []struct {
			Name                 string `json:"name"`
			NowMinute            int    `json:"nowMinute"`
			StartMinute          int    `json:"startMinute"`
			ExpectSent           bool   `json:"expectSent"`
			ExpectStartsAtMinute *int   `json:"expectStartsAtMinute"`
		} `json:"dueSoon"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	for _, tc := range c.DueSoon {
		t.Run(tc.Name, func(t *testing.T) {
			now := atMinute(tc.NowMinute)
			scheds := []routines.Schedule{{ID: "x", RoutineID: "r", Time: fmt.Sprintf("%02d:%02d", tc.StartMinute/60, tc.StartMinute%60), Days: []int{1, 2, 3, 4, 5, 6, 7}}}
			at, ok := nextStart(scheds, "r", now)
			if tc.ExpectStartsAtMinute == nil {
				if ok {
					t.Fatalf("startsAt %v, want none", at)
				}
			} else if !ok || !at.Equal(atMinute(*tc.ExpectStartsAtMinute)) {
				t.Fatalf("startsAt %v (found %v), want minute %d", at, ok, *tc.ExpectStartsAtMinute)
			}
			sent := dueSoon([]routines.Routine{{ID: "r"}}, scheds, now) != nil
			if sent != tc.ExpectSent {
				t.Fatalf("sent %v, want %v", sent, tc.ExpectSent)
			}
		})
	}
}

// TestStepActionCases runs the "stepActions" cases through routineFor: each action keeps its index and gets its label.
func TestStepActionCases(t *testing.T) {
	raw, err := os.ReadFile("../../contract/watch/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		StepActions []struct {
			Name    string `json:"name"`
			Actions []struct {
				Phase string `json:"phase"`
				Kind  string `json:"kind"`
			} `json:"actions"`
			Expect []struct {
				Index int    `json:"index"`
				Label string `json:"label"`
			} `json:"expect"`
		} `json:"stepActions"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	for _, tc := range c.StepActions {
		t.Run(tc.Name, func(t *testing.T) {
			st := routines.Step{ID: "s1", RoutineID: "r", Seconds: 60}
			for _, a := range tc.Actions {
				st.Actions = append(st.Actions, routines.Action{Phase: a.Phase, Kind: a.Kind})
			}
			got := routineFor(routines.Routine{ID: "r", Name: "R"}, []routines.Step{st}, nil, time.Now(), nil).Steps[0].Actions
			if len(got) != len(tc.Expect) {
				t.Fatalf("got %d actions, want %d", len(got), len(tc.Expect))
			}
			for i, want := range tc.Expect {
				if got[i].Index != want.Index || got[i].Label != want.Label {
					t.Fatalf("action %d: got %+v, want %+v", i, got[i], want)
				}
			}
		})
	}
}

// TestSnapshotStartingSoon: a routine due within 30 minutes with no run is sent as Starting soon (running false)
// with its start, its mode and its steps' actions by index.
func TestSnapshotStartingSoon(t *testing.T) {
	s := open(t)
	var cs []store.Change
	put := func(tbl, id string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		cs = append(cs, store.Change{Table: tbl, ID: id, UpdatedAt: base, DeviceID: "test", Data: b})
	}
	put("routines", "walk", routines.Routine{ID: "walk", Name: "Walk", Color: "teal", Mode: "flexible", Owner: "tudy"})
	put("steps", "w1", routines.Step{ID: "w1", RoutineID: "walk", Order: 0, Name: "Out", Seconds: 600, MinSeconds: 600,
		Actions: []routines.Action{{Phase: "start", Kind: "lights.off"}, {Phase: "end", Kind: "tv.on"}}})
	put("schedules", "ws", routines.Schedule{ID: "ws", RoutineID: "walk", Time: "07:00", Days: []int{1, 2, 3, 4, 5, 6, 7}})
	if _, err := s.Add(cs); err != nil {
		t.Fatal(err)
	}
	mux := rig(t, s, atMinute(400)) // 06:40, twenty minutes before the start
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/watch", nil))
	var snap struct {
		Routine *struct {
			Mode     string `json:"mode"`
			Running  bool   `json:"running"`
			StartsAt *int64 `json:"startsAt"`
			Steps    []struct {
				Actions []actionView `json:"actions"`
			} `json:"steps"`
		} `json:"routine"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	r := snap.Routine
	if r == nil || r.Running || r.Mode != "flexible" || r.StartsAt == nil || *r.StartsAt != atMinute(420).UnixMilli() {
		t.Fatalf("starting soon: %s", rec.Body.String())
	}
	if acts := r.Steps[0].Actions; len(acts) != 2 || acts[0] != (actionView{0, "Lights off"}) || acts[1] != (actionView{1, "Tv on"}) {
		t.Fatalf("step actions: %+v", acts)
	}
}

// A 40-step routine with 3 long-named actions a step comes out under the 6000-byte cap, current step kept (contract v7).
func TestSnapshotFitsBackgroundCap(t *testing.T) {
	s := open(t)
	var cs []store.Change
	put := func(tbl, id string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		cs = append(cs, store.Change{Table: tbl, ID: id, UpdatedAt: base, DeviceID: "test", Data: b})
	}
	put("routines", "big", routines.Routine{ID: "big", Name: "Big", Color: "teal", Mode: "timed", Owner: "tudy"})
	for i := 0; i < 40; i++ {
		put("steps", fmt.Sprintf("b%02d", i), routines.Step{ID: fmt.Sprintf("b%02d", i), RoutineID: "big", Order: i,
			Name: fmt.Sprintf("Step %d with a very long title that must be cut down", i), Seconds: 60, MinSeconds: 60,
			Actions: []routines.Action{{Phase: "start", Kind: "lights.off.in.the.whole.big.house.now"}, {Phase: "end", Kind: "tv.on"}, {Phase: "end", Kind: "lights.off"}}})
	}
	cur := "b05"
	put("runs", "r", routines.Run{ID: "r", RoutineID: "big", Date: "2026-12-16", StartedAt: base, Device: "test", CurrentStepID: &cur, StepStartedAt: base})
	if _, err := s.Add(cs); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	rig(t, s, time.UnixMilli(base+1000)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/watch", nil))
	var snap snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	st := snap.Routine.Steps
	if rec.Body.Len() >= 6000 || len(st) != 12 || st[0].ID != "b05" || len([]rune(st[0].Title)) != 32 || len([]rune(st[0].Actions[0].Label)) != 32 {
		t.Fatalf("size %d, steps %d, first %+v", rec.Body.Len(), len(st), st[0])
	}
}
