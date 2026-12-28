package workouts

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
	"github.com/tudy/tuditek-hub/modules/routines"
)

type hub struct {
	t *testing.T
	s *store.Store
	h http.Handler
	n int64
}

func start(t *testing.T) *hub {
	t.Helper()
	s, err := store.OpenStore(":memory:") // no disk: each row sent is a write of its own
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	mux := http.NewServeMux()
	Routes(mux, s)
	routines.Routes(mux, s, nil)
	return &hub{t: t, s: s, h: sync.Routes(mux, s, "secret", "", nil, nil)}
}

func (x *hub) do(method, path, body string) (int, string) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	x.h.ServeHTTP(w, r)
	return w.Code, strings.TrimSpace(w.Body.String())
}

// send posts one row the way a device does. Each is newer than the one before.
func (x *hub) send(table, data string) (int, string) {
	x.n++
	var id struct{ ID string }
	if err := json.Unmarshal([]byte(data), &id); err != nil {
		x.t.Fatal(err, data)
	}
	return x.do("POST", "/v1/changes", fmt.Sprintf(`{"changes":[{"table":%q,"id":%q,"updatedAt":%d,"deviceId":"phone","data":%s}]}`, table, id.ID, x.n, data))
}

func (x *hub) put(table, data string) {
	x.t.Helper()
	if code, body := x.send(table, data); code != 200 {
		x.t.Fatal(table, code, body)
	}
}

func (x *hub) set(workout, exercise string, number int, weight float64, reps int, at int64, rest int) {
	x.t.Helper()
	x.put("sets", fmt.Sprintf(`{"id":"%[1]s:%[2]s:%[3]d","workoutId":%[1]q,"exerciseId":%[2]q,"number":%[3]d,"weight":%[4]g,"reps":%[5]d,"at":%[6]d,"rest":%[7]d}`, workout, exercise, number, weight, reps, at, rest))
}

func (x *hub) answer(run string, now int64) *Answer {
	x.t.Helper()
	a, ok, err := ForRun(x.s, run, now)
	if err != nil || !ok {
		x.t.Fatal(ok, err)
	}
	return a
}

// gym is a routine Breakfast, Workout, Shower with a run at Breakfast, two days, three exercises, and Pull done once before.
func gym(t *testing.T) *hub {
	x := start(t)
	x.put("exercises", `{"id":"lat","name":"Lat pulldown","restSeconds":90,"weightStep":5,"note":"Seat 4"}`)
	x.put("exercises", `{"id":"row","name":"Dumbbell row","restSeconds":60,"weightStep":2.5,"note":""}`)
	x.put("exercises", `{"id":"press","name":"Leg press","restSeconds":120,"weightStep":10,"note":""}`)
	x.put("workout_days", `{"id":"pull","name":"Pull","order":0,"exercises":[{"exerciseId":"lat","sets":3},{"exerciseId":"row","sets":2}]}`)
	x.put("workout_days", `{"id":"legs","name":"Legs","order":1,"exercises":[{"exerciseId":"press","sets":3}]}`)
	x.put("routines", `{"id":"g","name":"Gym morning","color":"accent","mode":"timed"}`)
	x.put("steps", `{"id":"eat","routineId":"g","order":0,"name":"Breakfast","seconds":600,"minSeconds":600,"note":"","actions":[]}`)
	x.put("steps", `{"id":"wo","routineId":"g","order":1,"name":"Workout","seconds":3300,"minSeconds":3300,"note":"Workout","workout":"pull","actions":[]}`)
	x.put("steps", `{"id":"wash","routineId":"g","order":2,"name":"Shower","seconds":600,"minSeconds":600,"note":"","actions":[]}`)
	x.put("workouts", `{"id":"old:wo","runId":"old","stepId":"wo","dayId":"pull","startedAt":1000,"finishedAt":9000,"exercises":[{"exerciseId":"lat","sets":3},{"exerciseId":"row","sets":2}]}`)
	x.set("old:wo", "lat", 1, 120, 10, 2000, 90)
	x.set("old:wo", "lat", 2, 120, 9, 3000, 90)
	x.set("old:wo", "row", 1, 27.5, 12, 4000, 0)
	x.at("eat")
	return x
}

// at moves the run to a step.
func (x *hub) at(step string) {
	x.t.Helper()
	x.put("runs", fmt.Sprintf(`{"id":"now","routineId":"g","startedAt":100000,"stepStartedAt":100000,"currentStepId":%q}`, step))
}

const started = `{"id":"now:wo","runId":"now","stepId":"wo","dayId":"pull","startedAt":200000,"finishedAt":null,"exercises":[{"exerciseId":"lat","sets":3},{"exerciseId":"row","sets":2}]}`

func asJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func want(t *testing.T, got any, want string) {
	t.Helper()
	same(t, got, json.RawMessage(want))
}

func TestBeforeTheWorkoutTheAnswerIsTheDayWithLastTime(t *testing.T) {
	x := gym(t)
	code, body := x.do("GET", "/v1/workouts/run/now", "")
	if code != 200 {
		t.Fatal(code, body)
	}
	want(t, json.RawMessage(body), `{"runId":"now","stepId":"wo","workoutId":"now:wo","running":false,"day":{"id":"pull","name":"Pull"},"startedAt":null,"finishedAt":null,
	 "exercises":[
	  {"id":"lat","name":"Lat pulldown","note":"Seat 4","restSeconds":90,"weightStep":5,"sets":3,"skipped":false,"last":{"at":2000,"sets":[{"number":1,"weight":120,"reps":10},{"number":2,"weight":120,"reps":9}]},"best":{"weight":120,"reps":10},"today":[],"beaten":false},
	  {"id":"row","name":"Dumbbell row","note":"","restSeconds":60,"weightStep":2.5,"sets":2,"skipped":false,"last":{"at":4000,"sets":[{"number":1,"weight":27.5,"reps":12}]},"best":{"weight":27.5,"reps":12},"today":[],"beaten":false}],
	 "next":{"exerciseId":"lat","number":1,"weight":120,"reps":10},"rest":null}`)
}

func TestDuringTheWorkoutTheAnswerHasTodayAndTheRest(t *testing.T) {
	x := gym(t)
	x.at("wo")
	x.put("workouts", started)
	x.set("now:wo", "lat", 1, 125, 10, 300000, 90)
	a := x.answer("now", 342000)
	if !a.Running || *a.StartedAt != 200000 {
		t.Fatal(asJSON(a))
	}
	want(t, a.Exercises[0].Today, `[{"number":1,"weight":125,"reps":10,"at":300000}]`)
	want(t, a.Exercises[0].Best, `{"weight":120,"reps":10}`)
	want(t, a.Exercises[0].Beaten, `true`)
	want(t, a.Next, `{"exerciseId":"lat","number":2,"weight":125,"reps":9}`)
	want(t, a.Rest, `{"exerciseId":"lat","number":1,"startedAt":300000,"seconds":90,"endsAt":390000}`)
	if a = x.answer("now", 390000); a.Rest != nil {
		t.Fatal("a rest that is over still runs", asJSON(a.Rest))
	}
	x.put("workouts", strings.Replace(started, `"finishedAt":null`, `"finishedAt":350000`, 1))
	if a = x.answer("now", 351000); a.Rest != nil || a.FinishedAt == nil {
		t.Fatal("a finished workout still rests", asJSON(a))
	}
}

func TestTheAnswerIsGoneAfterTheWorkoutStep(t *testing.T) {
	x := gym(t)
	x.at("wash")
	if a := x.answer("now", 500000); a != nil {
		t.Fatal(asJSON(a))
	}
	if code, body := x.do("GET", "/v1/workouts/run/now", ""); code != 200 || body != "null" {
		t.Fatal(code, body)
	}
	if code, _ := x.do("GET", "/v1/workouts/run/nope", ""); code != 404 {
		t.Fatal(code)
	}
	x.at("eat")
	x.put("step_runs", `{"id":"now:wo","runId":"now","stepId":"wo","skipped":true,"at":1}`) // skipped ahead of its turn
	if a := x.answer("now", 500000); a != nil {
		t.Fatal("a skipped workout is still to come", asJSON(a))
	}
}

func TestChosenDayAndStartedEmpty(t *testing.T) {
	x := gym(t)
	x.put("steps", `{"id":"wo","routineId":"g","order":1,"name":"Workout","seconds":3300,"minSeconds":3300,"note":"Workout","workout":"next","actions":[]}`)
	if a := x.answer("now", 150000); a.Day == nil || a.Day.Name != "Legs" {
		t.Fatal("Pull was done last, so Legs is next", asJSON(a))
	}
	x.put("workouts", `{"id":"now:wo","runId":"now","stepId":"wo","dayId":null,"startedAt":200000,"finishedAt":null,"exercises":[]}`)
	a := x.answer("now", 250000)
	if a.Day != nil || len(a.Exercises) != 0 || a.Next != nil {
		t.Fatal(asJSON(a))
	}
	want(t, a.Exercises, `[]`)
}

func TestARemovedExerciseOrDayKeepsItsHistory(t *testing.T) {
	x := gym(t)
	x.at("wo")
	x.put("workouts", started)
	x.set("now:wo", "row", 1, 30, 10, 300000, 0)
	x.put("exercises", `{"id":"row","name":"Dumbbell row","restSeconds":60,"weightStep":2.5,"note":"","removed":true}`)
	x.put("workout_days", `{"id":"pull","name":"Pull","order":0,"exercises":[{"exerciseId":"lat","sets":3},{"exerciseId":"row","sets":2}],"removed":true}`)
	a := x.answer("now", 350000)
	if a.Day.Name != "Pull" || len(a.Exercises) != 2 || a.Exercises[1].Name != "Dumbbell row" || a.Exercises[1].Last == nil || len(a.Exercises[1].Today) != 1 {
		t.Fatal(asJSON(a))
	}
	// Even a row deleted outright leaves the sets.
	x.n++
	if _, err := x.s.Add([]store.Change{{Table: "exercises", ID: "row", UpdatedAt: x.n, DeviceID: "phone", Deleted: true, Data: json.RawMessage(`{}`)}}); err != nil {
		t.Fatal(err)
	}
	if a = x.answer("now", 350000); len(a.Exercises) != 2 || a.Exercises[1].Last == nil || len(a.Exercises[1].Today) != 1 {
		t.Fatal(asJSON(a))
	}
}

func TestARemovedExerciseIsNotStartedAgain(t *testing.T) {
	x := gym(t)
	x.put("exercises", `{"id":"lat","name":"Lat pulldown","restSeconds":90,"weightStep":5,"note":"","removed":true}`)
	if a := x.answer("now", 150000); len(a.Exercises) != 1 || a.Exercises[0].ID != "row" {
		t.Fatal(asJSON(a))
	}
}

func TestSetsOfADeletedWorkoutDoNotCount(t *testing.T) {
	x := gym(t)
	x.n++
	x.do("POST", "/v1/changes", fmt.Sprintf(`{"changes":[{"table":"workouts","id":"old:wo","updatedAt":%d,"deviceId":"phone","deleted":true,"data":{}}]}`, x.n))
	if a := x.answer("now", 150000); a.Exercises[0].Last != nil || a.Exercises[0].Best != nil {
		t.Fatal(asJSON(a))
	}
}

func TestABadRowIsRefusedByName(t *testing.T) {
	x := gym(t)
	if code, body := x.send("sets", `{"id":"now:wo:lat:1","workoutId":"now:wo","exerciseId":"lat","number":1,"weight":120.3,"reps":10,"at":1,"rest":0}`); code != 422 || !strings.Contains(body, "sets now:wo:lat:1: weight") {
		t.Fatal(code, body)
	}
	for _, table := range []string{"workout_days", "exercises", "workouts", "sets"} {
		if code, _ := x.send(table, `{"id":"x"}`); code != 422 {
			t.Errorf("%s takes an empty row", table)
		}
		if code, _ := x.send(table, `{"id":"x","name":5,"number":"one","runId":7}`); code != 422 {
			t.Errorf("%s takes a row of the wrong kind", table)
		}
	}
	// The row's own id must be the change's id, or one set would count twice.
	if code, body := x.do("POST", "/v1/changes", `{"changes":[{"table":"sets","id":"other","updatedAt":1,"deviceId":"p","data":{"id":"w:lat:1","workoutId":"w","exerciseId":"lat","number":1,"weight":1,"reps":1,"at":1,"rest":0}}]}`); code != 422 || !strings.Contains(body, "sets other: id") {
		t.Fatal(code, body)
	}
}

func TestAnOlderAppShowsAnOrdinaryStepAndLosesNothing(t *testing.T) {
	x := gym(t)
	if _, body := x.do("GET", "/v1/routines", ""); !strings.Contains(body, `"workout":"pull"`) {
		t.Fatal("GET /v1/routines dropped the step's workout", body)
	}
	old := `{"id":"wo","routineId":"g","order":1,"name":"Lift","seconds":3000,"minSeconds":3000,"note":"%s","actions":[]}`
	x.put("steps", fmt.Sprintf(old, "Workout · Towel")) // it wrote the row back without the field it doesn't know
	_, body := x.do("GET", "/v1/routines", "")
	if !strings.Contains(body, `"workout":"pull"`) || !strings.Contains(body, `"name":"Lift"`) {
		t.Fatal(body)
	}
	x.put("steps", fmt.Sprintf(old, "Timer")) // it made the step another kind: no workout any more
	if _, body := x.do("GET", "/v1/routines", ""); strings.Contains(body, `"workout"`) {
		t.Fatal(body)
	}
	if a := x.answer("now", 150000); a != nil {
		t.Fatal(asJSON(a))
	}
}

// The phone and the watch log and correct one workout out of reach of each other. Whatever order the hub hears it in, the answer is one.
func TestTwoDevicesOfflineEndWithTheSameSetsInEveryOrder(t *testing.T) {
	type press struct {
		number  int
		weight  float64
		reps    int
		at      int64
		updated int64
		device  string
		deleted bool
	}
	log := []press{
		{1, 120, 10, 300000, 300000, "watch", false},
		{1, 120, 9, 300000, 420000, "phone", false}, // corrected on the phone
		{2, 120, 9, 400000, 400000, "phone", false},
		{2, 125, 8, 400000, 400000, "watch", false}, // the same set at the same moment
		{3, 125, 7, 500000, 500000, "watch", false},
		{3, 125, 7, 500000, 503000, "watch", true}, // taken back
	}
	x := gym(t)
	// Every order is a workout of its own in one store, each with its first press sent twice.
	var all []store.Change
	orders := 0
	everyOrder(log, func(ps []press) {
		workout := fmt.Sprintf("now%d:wo", orders)
		orders++
		for _, p := range append(ps, ps[0]) {
			id := fmt.Sprintf("%s:lat:%d", workout, p.number)
			all = append(all, store.Change{Table: "sets", ID: id, UpdatedAt: p.updated, DeviceID: p.device, Deleted: p.deleted, Data: json.RawMessage(
				fmt.Sprintf(`{"id":%q,"workoutId":%q,"exerciseId":"lat","number":%d,"weight":%g,"reps":%d,"at":%d,"rest":90}`, id, workout, p.number, p.weight, p.reps, p.at))})
		}
	})
	if orders != 720 {
		t.Fatal(orders)
	}
	if _, err := x.s.Add(all); err != nil {
		t.Fatal(err)
	}
	sets, err := load(x.s, "sets", func(string, *Set) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	in := map[string][]Set{}
	for _, s := range sets {
		in[s.WorkoutID] = append(in[s.WorkoutID], s)
	}
	for i := range orders {
		got := in[fmt.Sprintf("now%d:wo", i)]
		slices.SortFunc(got, byNumber)
		want(t, done(got, true), `[{"number":1,"weight":120,"reps":9,"at":300000},{"number":2,"weight":125,"reps":8,"at":400000}]`)
	}
	x.put("runs", `{"id":"now719","routineId":"g","startedAt":100000,"stepStartedAt":100000,"currentStepId":"wo"}`)
	x.put("workouts", strings.ReplaceAll(started, `"now`, `"now719`))
	a := x.answer("now719", 450000)
	want(t, a.Exercises[0].Today, `[{"number":1,"weight":120,"reps":9,"at":300000},{"number":2,"weight":125,"reps":8,"at":400000}]`)
	want(t, a.Next, `{"exerciseId":"lat","number":3,"weight":125,"reps":9}`)
}
