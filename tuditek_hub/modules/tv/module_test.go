package tv

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	hubsync "github.com/tudy/tuditek-hub/core/sync"
	"github.com/tudy/tuditek-hub/modules/routines"
	"github.com/tudy/tuditek-hub/modules/workouts"
)

type house struct {
	e     []mirror.Entity
	stale bool
}

func (h *house) Entities() ([]mirror.Entity, bool, int64) { return h.e, h.stale, 0 }
func (*house) TimeZone() *time.Location                   { return time.UTC }

type hub struct {
	t   *testing.T
	s   *store.Store
	h   http.Handler
	n   int64
	who hubsync.Viewer
	in  *house
}

func start(t *testing.T) *hub {
	s, err := store.OpenStore(":memory:") // no disk: each row is a write of its own
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	x := &hub{t: t, s: s, who: hubsync.Viewer{Household: true}}
	mux := http.NewServeMux()
	x.in = &house{e: []mirror.Entity{{EntityID: "weather.home", State: "snowy", Attributes: map[string]any{"temperature": -3.0, "temperature_unit": "°C", "wind_speed": 20.0, "wind_speed_unit": "km/h"}}}}
	Routes(mux, s, x.in, func(*http.Request) hubsync.Viewer { return x.who })
	x.h = Open(mux)
	return x
}

func (x *hub) put(table, id, data string) {
	x.t.Helper()
	x.n++
	if _, err := x.s.Add([]store.Change{{Table: table, ID: id, UpdatedAt: x.n, DeviceID: "phone", Data: json.RawMessage(data)}}); err != nil {
		x.t.Fatal(err)
	}
}

func (x *hub) get() Answer {
	x.t.Helper()
	w := httptest.NewRecorder()
	x.h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	var a Answer
	if err := json.Unmarshal(w.Body.Bytes(), &a); w.Code != 200 || err != nil {
		x.t.Fatal(w.Code, w.Body, err)
	}
	return a
}

// A whole run as the phone writes it: started, next step with a "+2" behind it, finished, and gone again.
func TestARunFromStartToEnd(t *testing.T) {
	x := start(t)
	if a := x.get(); a.Run != nil || a.Workout != nil || a.Tasks == nil || len(a.Tasks) != 0 || a.Weather == nil || a.Weather.Condition != "snowy" || math.Round(*a.Weather.Feels) != -9 {
		t.Fatalf("an empty hub: %+v %+v", a, a.Weather)
	}
	x.put("routines", "r", `{"id":"r","name":"Morning","taskId":"habit"}`)
	x.put("steps", "b", `{"id":"b","routineId":"r","order":1,"name":"Shower","emoji":"🚿","seconds":480,"minSeconds":480}`)
	x.put("steps", "a", `{"id":"a","routineId":"r","order":0,"name":"Brush teeth","seconds":120,"minSeconds":120}`)
	x.put("tasks", "habit", `{"id":"habit","title":"Morning routine"}`)
	x.put("tasks", "milk", `{"id":"milk","title":"Buy milk","owner":"ash"}`)
	begun := time.Now().UnixMilli() - 200_000
	run := func(step string, more string) {
		x.put("runs", "1", fmt.Sprintf(`{"id":"1","routineId":"r","startedAt":%d,"stepStartedAt":%d,"currentStepId":%s%s}`, begun, begun+1000, step, more))
	}
	run(`"a"`, "")
	a := x.get()
	if a.Run == nil || a.Workout != nil || a.Run.At != 0 || a.Run.Name != "Morning" || a.Run.Steps[1].Emoji != "🚿" || a.Run.GoalAt != begun+600_000 {
		t.Fatalf("running: %+v", a.Run)
	}
	if len(a.Tasks) != 1 || a.Tasks[0].Title != "Buy milk" {
		t.Fatalf("the routine's own habit is not a task: %+v", a.Tasks)
	}
	x.put("step_runs", "1:a", `{"id":"1:a","runId":"1","stepId":"a","extraSeconds":120}`)
	run(`"b"`, `,"leaveByAt":null,"extraSeconds":120`)
	if a = x.get(); a.Run.At != 1 || a.Run.GoalAt != begun+840_000 {
		t.Fatalf("every +2 moves the goal: %+v", a.Run)
	}
	run(`"b"`, fmt.Sprintf(`,"leaveByAt":%d`, begun+900_000))
	if a = x.get(); a.Run.GoalAt != begun+900_000 {
		t.Fatalf("the leave-by time is the goal: %+v", a.Run)
	}
	run(`null`, fmt.Sprintf(`,"finishedAt":%d`, time.Now().UnixMilli()-1000))
	if a = x.get(); a.Run == nil || a.Run.FinishedAt == nil || a.Run.At != 1 {
		t.Fatalf("just finished: %+v", a.Run)
	}
	run(`null`, fmt.Sprintf(`,"finishedAt":%d`, time.Now().UnixMilli()-200_000))
	if a = x.get(); a.Run != nil {
		t.Fatalf("finished a while ago: %+v", a.Run)
	}
	run(`"b"`, `,"abandoned":true`)
	if a = x.get(); a.Run != nil {
		t.Fatalf("stopped: %+v", a.Run)
	}
	x.who = hubsync.Viewer{Person: "someone"}
	if a = x.get(); len(a.Tasks) != 0 {
		t.Fatalf("another person's tasks: %+v", a.Tasks)
	}
}

// gym is Breakfast, Coffee, Workout, Shower with a run 200 s into Breakfast, and a day done once before.
func gym(t *testing.T) (x *hub, begun int64, at func(step, more string)) {
	x = start(t)
	x.put("exercises", "lat", `{"id":"lat","name":"Lat pulldown","restSeconds":90,"weightStep":5,"note":"Seat 4"}`)
	x.put("workout_days", "pull", `{"id":"pull","name":"Pull","order":0,"exercises":[{"exerciseId":"lat","sets":3}]}`)
	x.put("routines", "g", `{"id":"g","name":"Gym morning"}`)
	for i, st := range []string{`"id":"eat","name":"Breakfast","seconds":600`, `"id":"cup","name":"Coffee","seconds":300`, `"id":"wo","name":"Workout","seconds":3300,"note":"Workout"`, `"id":"wash","name":"Shower","seconds":600`} {
		id, _, _ := strings.Cut(st[6:], `"`)
		x.put("steps", id, fmt.Sprintf(`{%s,"routineId":"g","order":%d}`, st, i))
	}
	x.put("workouts", "old:wo", `{"id":"old:wo","runId":"old","stepId":"wo","dayId":"pull","startedAt":1000,"finishedAt":9000,"exercises":[{"exerciseId":"lat","sets":3}]}`)
	x.lift("old:wo", 1, 120, 2000, 90)
	begun = time.Now().UnixMilli() - 200_000
	at = func(step, more string) {
		x.put("runs", "now", fmt.Sprintf(`{"id":"now","routineId":"g","startedAt":%d,"stepStartedAt":%d,"currentStepId":%q%s}`, begun, begun, step, more))
	}
	at("eat", "")
	return
}

func (x *hub) lift(workout string, number, weight int, at int64, rest int) {
	x.t.Helper()
	id := fmt.Sprintf("%s:lat:%d", workout, number)
	x.put("sets", id, fmt.Sprintf(`{"id":%q,"workoutId":%q,"exerciseId":"lat","number":%d,"weight":%d,"reps":10,"at":%d,"rest":%d}`, id, workout, number, weight, at, rest))
}

func TestTheWorkoutToComeIsThereWithLastTime(t *testing.T) {
	x, begun, at := gym(t)
	a := x.get()
	w := a.Workout
	if w == nil || w.Running || w.Day == nil || w.Day.Name != "Pull" || w.Seconds != 3300 || w.UpAt != a.Now+(400+300)*1000 || w.Rest != nil {
		t.Fatalf("to come: %+v", w)
	}
	if e := w.Exercises; len(e) != 1 || e[0].Last.At != 2000 || e[0].Last.Sets[0].Weight != 120 || e[0].Best.Reps != 10 || len(e[0].Today) != 0 {
		t.Fatalf("last time and best: %+v", e)
	}
	if a.Run.Name != "Gym morning" || len(a.Run.Steps) != 4 || a.Tasks == nil || a.Weather == nil {
		t.Fatalf("what a version 1 board reads: %+v", a)
	}
	at("eat", fmt.Sprintf(`,"extraSeconds":120,"pausedAt":%d`, begun+100_000)) // the time it is up waits with the pause
	if a = x.get(); a.Workout.UpAt != a.Now+(620+300)*1000 {
		t.Fatalf("paused, with a +2: %d", a.Workout.UpAt-a.Now)
	}
	x.put("step_runs", "now:cup", `{"id":"now:cup","runId":"now","stepId":"cup","skipped":true}`)
	if a = x.get(); a.Workout.UpAt != a.Now+620*1000 {
		t.Fatalf("a step skipped ahead takes no time: %d", a.Workout.UpAt-a.Now)
	}
	x.put("step_runs", "now:wo", `{"id":"now:wo","runId":"now","stepId":"wo","skipped":true}`)
	if a = x.get(); a.Workout != nil || a.Run == nil {
		t.Fatalf("the workout itself skipped: %+v", a.Workout)
	}
}

func TestTheRunningWorkoutHasTodayAndTheRestAndThenIsGone(t *testing.T) {
	x, begun, at := gym(t)
	at("wo", "")
	x.put("workouts", "now:wo", fmt.Sprintf(`{"id":"now:wo","runId":"now","stepId":"wo","dayId":"pull","startedAt":%d,"exercises":[{"exerciseId":"lat","sets":3}]}`, begun))
	set := time.Now().UnixMilli() - 10_000
	x.lift("now:wo", 1, 125, set, 90)
	w := x.get().Workout
	if w == nil || !w.Running || w.UpAt != begun || w.Exercises[0].Today[0].Weight != 125 || !w.Exercises[0].Beaten || w.Next.Number != 2 {
		t.Fatalf("running: %+v", w)
	}
	if w.Rest == nil || w.Rest.EndsAt != set+90_000 || w.Rest.Seconds != 90 {
		t.Fatalf("the rest: %+v", w.Rest)
	}
	at("wash", "")
	if a := x.get(); a.Workout != nil || a.Run == nil {
		t.Fatalf("after its step: %+v", a.Workout)
	}
	at("wash", fmt.Sprintf(`,"finishedAt":%d`, time.Now().UnixMilli()))
	if a := x.get(); a.Workout != nil || a.Run == nil {
		t.Fatalf("after the run: %+v", a.Workout)
	}
}

// The answer is kept for up to a minute, but a rest ends on its second, and the kept answer stays as it was.
func TestAKeptRestEndsOnTime(t *testing.T) {
	kept := Workout{Answer: &workouts.Answer{Running: true, Rest: &workouts.Rest{EndsAt: 5000}}}
	run := &routines.Showing{Steps: []routines.ShowStep{{}}}
	if kept.at(4999, run, &house{}).Rest == nil || kept.at(5000, run, &house{}).Rest != nil || kept.Rest == nil {
		t.Fatal("a rest runs to its end and no further")
	}
}

func TestAtHome(t *testing.T) {
	x, _, _ := gym(t)
	sky := x.in.e
	for _, c := range []struct {
		states string
		stale  bool
		want   string
	}{{"home", false, "true"}, {"not_home", false, "false"}, {"Work", false, "false"}, {"unknown", false, "null"}, {"unavailable", false, "null"}, {"", false, "null"},
		{"home", true, "null"}, {"home home", false, "true"}, {"not_home Work", false, "false"}, {"home not_home", false, "null"}, {"home unknown", false, "null"}} {
		x.in.e, x.in.stale = sky, c.stale
		for i, state := range strings.Fields(c.states) {
			x.in.e = append(slices.Clone(x.in.e), mirror.Entity{EntityID: fmt.Sprint("person.p", i), State: state})
		}
		if got, _ := json.Marshal(x.get().Workout.AtHome); string(got) != c.want {
			t.Errorf("%q, stale %v: %s, not %s", c.states, c.stale, got, c.want)
		}
	}
}

// The TV has a read-only key: it gets the workout here, and the workouts' own address stays shut.
func TestAReadOnlyKeyGetsTheWorkout(t *testing.T) {
	x, _, _ := gym(t)
	d, err := auth.Open(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := d.EnrollReadOnly("tv")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Routes(mux, x.s, x.in, func(*http.Request) hubsync.Viewer { return x.who })
	workouts.Routes(mux, x.s)
	h := hubsync.Routes(mux, x.s, "secret", "", d, nil)
	for p, code := range map[string]int{path: 200, "/v1/workouts/run/now": 403} {
		r := httptest.NewRequest("GET", p, nil)
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code || code == 200 && !strings.Contains(w.Body.String(), `"workout":{"runId":"now"`) {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
}

// The TV's page is a file on the TV, so its browser asks first; that question carries no key and must be answered.
func TestTheTVMayAskFromItsOwnFile(t *testing.T) {
	h := Open(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "unauthorized", 401) }))
	for _, c := range []struct {
		method, path string
		code         int
		open         string
	}{{"OPTIONS", path, 204, "*"}, {"GET", path, 401, "*"}, {"OPTIONS", "/v1/live", 204, "*"}, {"OPTIONS", "/v1/changes", 401, ""}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
		if w.Code != c.code || w.Header().Get("Access-Control-Allow-Origin") != c.open {
			t.Errorf("%s %s: %d %q", c.method, c.path, w.Code, w.Header().Get("Access-Control-Allow-Origin"))
		}
	}
}

func BenchmarkAnswer(b *testing.B) {
	s, _ := store.OpenStore(":memory:")
	defer s.Close()
	cs := []store.Change{}
	for i := 0; i < 20000; i++ {
		cs = append(cs, store.Change{Table: []string{"completions", "step_runs", "runs", "tasks"}[i%4], ID: fmt.Sprint(i / 4), UpdatedAt: int64(i), DeviceID: "p", Data: json.RawMessage(fmt.Sprintf(`{"id":"%d","title":"t","taskId":"%d","runId":"%d"}`, i/4, i%100, i))})
	}
	if _, err := s.Add(cs); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < b.N; i++ {
		if _, err := read(s, hubsync.Viewer{Household: true}, time.Now()); err != nil {
			b.Fatal(err)
		}
	}
}

// A workout started in Liftz is on the TV, without the name of the routine behind it.
func TestAWorkoutFromLiftzIsCalledWorkout(t *testing.T) {
	x := start(t)
	x.put("routines", "liftz", `{"id":"liftz","name":"Liftz"}`)
	x.put("steps", "w", `{"id":"w","routineId":"liftz","order":0,"name":"Workout","seconds":2700,"minSeconds":2700}`)
	at := time.Now().UnixMilli() - 1000
	x.put("runs", "1", fmt.Sprintf(`{"id":"1","routineId":"liftz","startedAt":%d,"stepStartedAt":%d,"currentStepId":"w"}`, at, at))
	if a := x.get(); a.Run == nil || a.Run.Name != "Workout" {
		t.Fatalf("%+v", a.Run)
	}
}
