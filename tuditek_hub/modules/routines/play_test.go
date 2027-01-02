package routines

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	hubsync "github.com/tudy/tuditek-hub/core/sync"
)

// thu is a Thursday, 07:30 UTC.
var thu = time.Date(2026, 12, 17, 7, 30, 0, 0, time.UTC).UnixMilli()

const minute = 60000

func (r *rig) tick(at int64) { r.tr.Line(mirror.Line{Type: "tick", T: at}) }

func light(phase, id string) map[string]any {
	return map[string]any{"phase": phase, "kind": "ha.service", "args": map[string]any{"domain": "light", "service": "turn_on", "entityId": []string{id}, "data": map[string]any{}}}
}

// routine puts a routine that starts by itself on Thursdays at 07:30, with one light for each step; auto says which move on alone.
func (r *rig) routine(t *testing.T, id, name string, auto ...bool) {
	t.Helper()
	r.put(t, "routines", id, map[string]any{"id": id, "name": name, "start": "auto", "taskId": "habit-" + id})
	r.put(t, "schedules", "sc-"+id, map[string]any{"id": "sc-" + id, "routineId": id, "time": "07:30", "days": []int{4}})
	for i, a := range auto {
		st := fmt.Sprintf("%s%d", id, i+1)
		r.put(t, "steps", st, map[string]any{"id": st, "routineId": id, "order": i, "name": "Step " + st, "seconds": 60, "minSeconds": 60, "auto": a,
			"actions": []any{light("start", "light."+st)}})
	}
}

func (r *rig) run(t *testing.T) Run {
	t.Helper()
	runs, err := load[Run](r.s, "runs")
	if err != nil || len(runs) == 0 {
		t.Fatalf("runs = %v, %v", runs, err)
	}
	return runs[len(runs)-1]
}

func (r *rig) called() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{}
	for _, c := range r.calls {
		var a struct{ EntityID []string }
		json.Unmarshal([]byte(c), &a)
		out = append(out, a.EntityID...)
	}
	return out
}

func (r *rig) titles(t *testing.T) []string {
	t.Helper()
	out := []string{}
	for _, c := range r.tr.Cards(time.Now()) {
		out = append(out, c.Title)
	}
	return out
}

// send is a device's own rows through POST /v1/changes, as the phone writes them.
func (r *rig) send(t *testing.T, cs ...store.Change) {
	t.Helper()
	h := hubsync.Routes(http.NewServeMux(), r.s, "tok", "", nil, nil)
	b, _ := json.Marshal(map[string]any{"changes": cs})
	req := httptest.NewRequest("POST", "/v1/changes", strings.NewReader(string(b)))
	req.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("changes: %d %s", w.Code, w.Body)
	}
}

func raw(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

// routinez-001: with no device open, the hub does all four steps, closes the run and ticks the habit.
func TestGoodnightIsPlayedToTheEnd(t *testing.T) {
	r := newRig(t)
	r.routine(t, "g", "Goodnight", true, true, true, true)
	for i := int64(0); i <= 5; i++ {
		r.tick(thu + i*minute)
	}
	if got := r.called(); !reflect.DeepEqual(got, []string{"light.g1", "light.g2", "light.g3", "light.g4"}) {
		t.Errorf("lights = %v, want all four in order", got)
	}
	run := r.run(t)
	if run.FinishedAt == nil || *run.FinishedAt != thu+4*minute {
		t.Errorf("run = %+v, want finished after four minutes", run)
	}
	if over, _ := load[StepRun](r.s, "step_runs"); len(over) != 4 {
		t.Errorf("step_runs = %v, want four", over)
	}
	if done, _ := r.s.Seen("completions", run.ID+":routine", 0); !done {
		t.Error("the habit is not ticked")
	}
}

// A step for a person waits, for hours, and a press from any device moves it on.
func TestPersonStepWaitsForAPress(t *testing.T) {
	r := newRig(t)
	r.routine(t, "m", "Morning", true, false, true)
	for i := int64(0); i <= 30; i++ {
		r.tick(thu + i*minute)
	}
	run := r.run(t)
	if *run.CurrentStepID != "m2" {
		t.Fatalf("at %s, want m2", *run.CurrentStepID)
	}
	if err := r.tr.Press(run.ID, Press{Type: "done", StepID: "m2", At: thu + 30*minute}); err != nil {
		t.Fatal(err)
	}
	r.tick(thu + 32*minute)
	if run = r.run(t); run.FinishedAt == nil || len(r.called()) != 3 {
		t.Errorf("run = %+v calls %v, want finished", run, r.called())
	}
}

// routinez-003: two devices press Done on the same step at once: one step is done. The same press sent again counts once.
func TestPressesAtOnceEndAtTheSameStep(t *testing.T) {
	r := newRig(t)
	r.routine(t, "m", "Morning", false, false, false)
	r.tick(thu)
	id := r.run(t).ID
	done := make(chan error)
	for range 2 {
		go func() { done <- r.tr.Press(id, Press{Type: "done", StepID: "m1", At: thu + 5000}) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		r.tr.Press(id, Press{ID: "p1", Type: "add", StepID: "m2", At: thu + 6000})
	}
	if run := r.run(t); *run.CurrentStepID != "m2" || run.ExtraSeconds != 120 {
		t.Errorf("run = %+v, want step m2 with one +2", run)
	}
}

// An app older than this writes the whole row. One written before it knew of the PC's press does not take the run back,
// and one written after it moves the run on; what only the hub knows stays.
func TestOlderAppsRowDoesNotTakeTheRunBack(t *testing.T) {
	r := newRig(t)
	r.routine(t, "m", "Morning", false, false, false)
	r.tick(thu)
	before := r.run(t)
	if err := r.tr.Press(before.ID, Press{Type: "done", StepID: "m1", At: thu + 5000}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	before.ExtraSeconds, before.House = 120, nil
	r.send(t, store.Change{Table: "runs", ID: before.ID, UpdatedAt: now + 1000, DeviceID: "phone", Data: raw(before)})
	run := r.run(t)
	if *run.CurrentStepID != "m2" || run.ExtraSeconds != 0 {
		t.Errorf("run = %+v, want still at m2", run)
	}
	if run.House["m1:start:0"] != "done" {
		t.Errorf("house = %v, want what the lights did kept", run.House)
	}
	m3 := "m3"
	after := run
	after.CurrentStepID, after.StepStartedAt, after.House = &m3, now+2000, nil
	r.send(t, store.Change{Table: "runs", ID: run.ID, UpdatedAt: now + 2000, DeviceID: "phone", Data: raw(after)})
	if run = r.run(t); *run.CurrentStepID != "m3" || run.House["m1:start:0"] != "done" {
		t.Errorf("run = %+v, want at m3 with its house", run)
	}
	over := run
	over.Abandoned = true
	r.send(t, store.Change{Table: "runs", ID: run.ID, UpdatedAt: now + 3000, DeviceID: "phone", Data: raw(over)})
	if run = r.run(t); !run.Abandoned {
		t.Error("a stop on the phone must hold")
	}
}

// watch-004: a second run of the routine on the same day gets its number, whoever starts it.
func TestRunsOfADayAreNumbered(t *testing.T) {
	r := newRig(t)
	r.routine(t, "m", "Morning", false)
	r.tick(thu)
	first := r.run(t)
	if first.N != 0 {
		t.Errorf("first run n = %d, want none (1)", first.N)
	}
	r.tr.Press(first.ID, Press{Type: "done", StepID: "m1", At: thu + 5000})
	second, err := r.tr.Begin("m", "", webDevice, nil, nil, thu+10000)
	if err != nil || second.N != 2 {
		t.Errorf("second run = %+v, %v, want n 2", second, err)
	}
	third := Run{ID: "x", RoutineID: "m", Date: second.Date, StartedAt: thu + 20000, Device: "phone", CurrentStepID: second.CurrentStepID}
	r.send(t, store.Change{Table: "runs", ID: "x", UpdatedAt: thu + 20000, DeviceID: "phone", Data: raw(third)})
	runs, _ := load[Run](r.s, "runs")
	if got := runs[len(runs)-1]; got.ID != "x" || got.N != 3 {
		t.Errorf("third run = %+v, want n 3", got)
	}
}

// routinez-012: what the house did not do is kept in the run, told once where the phone looks, and can be tried again.
func TestFailedHouseStepIsTold(t *testing.T) {
	r := newRig(t)
	r.routine(t, "g", "Goodnight", true, true)
	r.down = true
	r.tick(thu)
	r.tick(thu + minute)
	r.tick(thu + 3*minute)
	run := r.run(t)
	if run.FinishedAt == nil || run.House["g1:start:0"] != "failed" || run.House["g2:start:0"] != "failed" {
		t.Fatalf("run = %+v, want finished with both lights failed", run)
	}
	if got := r.titles(t); !reflect.DeepEqual(got, []string{"Goodnight: 2 things didn't answer"}) {
		t.Errorf("cards = %v, want one for the run", got)
	}
	v, err := r.tr.View(run.ID)
	if err != nil || len(v.Failed) != 2 || v.Failed[0].What != "G1" || !v.Ticked {
		t.Errorf("view = %+v, %v", v, err)
	}
	r.tr.Press(run.ID, Press{Type: "again", House: "g1:start:0"})
	if r.run(t).House["g1:start:0"] != "failed" {
		t.Error("still down: it must stay failed")
	}
	r.down = false
	status, detail, err := r.tr.d.Run("tap", "routine.retry", raw(map[string]string{"runId": run.ID}), time.Now().UnixMilli(), "phone")
	if status != "done" || err != nil {
		t.Fatalf("retry: %s %s %v", status, detail, err)
	}
	<-r.tr.queue(func() {})
	if got := r.run(t).House; got["g1:start:0"] != "done" || got["g2:start:0"] != "done" || len(r.called()) != 2 {
		t.Errorf("house = %v calls %v, want both done once", got, r.called())
	}
	if got := r.titles(t); len(got) != 0 {
		t.Errorf("cards = %v, want none", got)
	}
}

// hubserver-014: a light that took the call and never answered is told like one that failed. Try again is a new action, once a press.
func TestALightThatNeverAnsweredCanBeTriedAgain(t *testing.T) {
	r := newRig(t)
	r.routine(t, "g", "Goodnight", true)
	r.mute = true
	r.tick(thu)
	r.tick(thu + 2*minute)
	run := r.run(t)
	if run.House["g1:start:0"] != "failed" || len(r.called()) != 1 {
		t.Fatalf("house = %v calls %v, want it told after one call", run.House, r.called())
	}
	r.mute = false
	r.tr.Press(run.ID, Press{Type: "again", House: "g1:start:0"})
	if got := r.run(t).House["g1:start:0"]; got != "done" || len(r.called()) != 2 {
		t.Errorf("after Try again: %s, calls %v", got, r.called())
	}
}

// A device that plays the run itself sends its actions first and its row after: the failure is still told.
func TestFailureBeforeItsRunIsTold(t *testing.T) {
	r := newRig(t)
	r.routine(t, "m", "Morning", false)
	r.down = true
	r.tr.d.Run("p1:m1:start:0", "ha.service", raw(map[string]any{"entityId": []string{"light.m1"}}), time.Now().UnixMilli(), "phone")
	m1 := "m1"
	r.send(t, store.Change{Table: "runs", ID: "p1", UpdatedAt: thu, DeviceID: "phone", Data: raw(Run{ID: "p1", RoutineID: "m", StartedAt: thu, CurrentStepID: &m1, StepStartedAt: thu})})
	r.tick(thu + 3600*1000)
	if got := r.titles(t); !reflect.DeepEqual(got, []string{"Morning: M1 didn't answer"}) {
		t.Errorf("cards = %v", got)
	}
}

// routinez-021: a start missed by a few minutes is made up for, a later one is asked about, and each is dealt with once.
func TestMissedStarts(t *testing.T) {
	restart := func(r *rig) {
		r.tr = NewTriggers(r.tr.Player)
	}
	r := newRig(t)
	r.routine(t, "m", "Morning", false)
	r.tick(thu - 10*minute)
	restart(r)
	r.tick(thu + 9*minute)
	if run := r.run(t); run.StartedAt != thu+9*minute {
		t.Errorf("run = %+v, want started late", run)
	}
	restart(r)
	r.tick(thu + 10*minute)
	if runs, _ := load[Run](r.s, "runs"); len(runs) != 1 {
		t.Errorf("runs = %v, want one", runs)
	}

	r = newRig(t)
	r.routine(t, "m", "Morning", false)
	r.tick(thu - 10*minute)
	restart(r)
	r.tick(thu + 40*minute)
	restart(r)
	r.tick(thu + 41*minute)
	if runs, _ := load[Run](r.s, "runs"); len(runs) != 0 {
		t.Errorf("runs = %v, want none so late", runs)
	}
	if got := r.titles(t); !reflect.DeepEqual(got, []string{"Morning did not start at 7:30"}) {
		t.Errorf("cards = %v", got)
	}

	r = newRig(t) // the first minute ever, and a holiday that is not known yet
	r.routine(t, "m", "Morning", false)
	r.tick(thu + 40*minute)
	if got := r.titles(t); len(got) != 0 {
		t.Errorf("cards = %v, want none for a time before the hub knew of this", got)
	}
	r = newRig(t)
	r.routine(t, "m", "Morning", false)
	r.put(t, "routines", "m", map[string]any{"id": "m", "name": "Morning", "start": "auto", "skipCalendar": "calendar.holidays"})
	r.s.Add([]store.Change{{Table: "routines", ID: "m", UpdatedAt: 2, DeviceID: "t", Data: raw(map[string]any{"id": "m", "name": "Morning", "start": "auto", "skipCalendar": "calendar.holidays"})}})
	r.tick(thu - 10*minute)
	r.tick(thu + minute)
	r.tr.Line(mirror.Line{Type: "snapshot", T: thu + minute, States: []mirror.Entity{{EntityID: "calendar.holidays", State: "on"}}})
	r.tick(thu + 2*minute)
	if runs, _ := load[Run](r.s, "runs"); len(runs) != 0 {
		t.Errorf("runs = %v, want none on a holiday", runs)
	}
}

// routinez-041: a step starts a timer, which rings with a card, and the last step starts the next routine.
func TestTimerAndNextRoutine(t *testing.T) {
	r := newRig(t)
	r.routine(t, "g", "Goodnight", true)
	r.put(t, "routines", "n", map[string]any{"id": "n", "name": "Night"})
	r.put(t, "steps", "n1", map[string]any{"id": "n1", "routineId": "n", "name": "Sleep", "seconds": 60, "actions": []any{light("start", "light.n1")}})
	r.s.Add([]store.Change{{Table: "steps", ID: "g1", UpdatedAt: 2, DeviceID: "t", Data: raw(map[string]any{"id": "g1", "routineId": "g", "name": "Tea", "seconds": 60, "auto": true, "actions": []any{
		map[string]any{"phase": "start", "kind": "timer.start", "args": map[string]any{"label": "Tea", "minutes": 3}},
		map[string]any{"phase": "end", "kind": "routine.start", "args": map[string]any{"routineId": "n"}},
	}})}})
	r.tick(thu)
	id := r.run(t).ID
	if got := r.run(t).Timers; len(got) != 1 || got[0].EndsAt != thu+3*minute || got[0].Label != "Tea" {
		t.Errorf("timers = %+v", got)
	}
	r.tick(thu + minute)
	if v, _ := r.tr.View(id); v.NextRun != "next:"+id || v.Run.FinishedAt == nil {
		t.Errorf("view = %+v, want the next routine's run", v)
	}
	if got := r.called(); !reflect.DeepEqual(got, []string{"light.n1"}) {
		t.Errorf("lights = %v", got)
	}
	r.tick(thu + 3*minute)
	r.tick(thu + 4*minute)
	if got := r.titles(t); !reflect.DeepEqual(got, []string{"Tea: time is up"}) {
		t.Errorf("cards = %v", got)
	}
}

// routinez-040: "Counts as done from" decides on the tick, and a run with every step skipped never ticks.
func TestTicksHabit(t *testing.T) {
	for _, c := range []struct {
		skipped []bool
		percent int
		want    bool
	}{{nil, 100, true}, {[]bool{true, true}, 0, false}, {[]bool{false, true}, 50, true}, {[]bool{false, true}, 51, false}, {[]bool{false, true}, 0, true}} {
		if got := TicksHabit(c.skipped, c.percent); got != c.want {
			t.Errorf("TicksHabit(%v, %d) = %v", c.skipped, c.percent, got)
		}
	}
	r := newRig(t)
	r.routine(t, "m", "Morning", false, false)
	r.put(t, "prefs", "routineDoneAt", map[string]any{"id": "routineDoneAt", "value": 80})
	r.tick(thu)
	id := r.run(t).ID
	r.tr.Press(id, Press{Type: "done", StepID: "m1", At: thu + 5000})
	r.tr.Press(id, Press{Type: "skip", StepID: "m2", At: thu + 6000})
	if v, _ := r.tr.View(id); v.Run.FinishedAt == nil || v.Ticked {
		t.Errorf("view = %+v, want finished and not ticked at half of 80 %%", v)
	}
}

// The calls as the web page uses them: start, press, read; starting again opens the same run.
func TestPlayerCalls(t *testing.T) {
	r := newRig(t)
	r.routine(t, "m", "Morning", false, false)
	mux := http.NewServeMux()
	r.tr.Routes(mux)
	call := func(method, path, body string, want int) RunView {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		var v RunView
		if w.Code != want || want == 200 && json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body, want)
		}
		return v
	}
	v := call("POST", "/v1/routines/m/start", fmt.Sprintf(`{"at":%d,"availableSeconds":120}`, thu), 200)
	again := call("POST", "/v1/routines/m/start", fmt.Sprintf(`{"at":%d}`, thu+5000), 200)
	if v.Name != "Morning" || len(v.Steps) != 2 || v.Run.Device != "web" || again.Run.ID != v.Run.ID {
		t.Fatalf("start = %+v, again %+v", v, again.Run)
	}
	p := "/v1/routines/runs/" + v.Run.ID
	v = call("POST", p+"/press", fmt.Sprintf(`{"type":"done","stepId":"m1","at":%d}`, thu+30000), 200)
	if *v.Run.CurrentStepID != "m2" || v.Steps[0].Over != "done" || v.Run.House["m2:start:0"] != "done" {
		t.Errorf("after done: %+v", v)
	}
	v = call("POST", p+"/press", fmt.Sprintf(`{"type":"back","stepId":"m2","at":%d}`, thu+40000), 200)
	if *v.Run.CurrentStepID != "m1" || v.Run.StepStartedAt != thu+10000 || v.Steps[0].Over != "" {
		t.Errorf("after back: %+v", v)
	}
	call("POST", p+"/press", `{"type":"stop","stepId":"m1"}`, 200)
	if v = call("GET", p, "", 200); !v.Run.Abandoned {
		t.Errorf("after stop: %+v", v)
	}
	call("GET", "/v1/routines/runs/none", "", 404)
	call("POST", p+"/press", `{"type":"dance"}`, 400)
	call("POST", "/v1/routines/none/start", `{}`, 404)
}
