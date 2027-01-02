package workouts

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/modules/routines"
)

// pullV2 is the day Pull as an app that knows version 2 writes it: two exercises that take turns, each set planned.
const pullV2 = `{"v":2,"id":"pull","name":"Pull","order":0,"minutes":45,"shortMinutes":20,"when":"1","home":[{"exerciseId":"row","sets":4}],"exercises":[
	{"exerciseId":"lat","sets":2,"pair":true,"plan":[{"kind":"warmup","weight":60,"reps":12,"rest":45},{"kind":"work","weight":130,"reps":8,"rest":100,"short":true}]},
	{"exerciseId":"row","sets":1,"move":150,"plan":[{"kind":"work","weight":null,"reps":null,"rest":70,"short":true}]}]}`

// row is the newest row of an id, as the hub gives it back.
func (x *hub) row(table, id string) map[string]any {
	x.t.Helper()
	cs, err := x.s.Latest(table)
	if err != nil {
		x.t.Fatal(err)
	}
	for _, c := range cs {
		if c.ID == id {
			var v map[string]any
			if err := json.Unmarshal(c.Data, &v); err != nil {
				x.t.Fatal(err)
			}
			delete(v, "owner") // the hub's own stamp
			return v
		}
	}
	x.t.Fatal("no row", table, id)
	return nil
}

// batch posts rows with their own times, as a device does that was offline.
func (x *hub) batch(rows ...string) {
	x.t.Helper()
	if code, body := x.do("POST", "/v1/changes", `{"changes":[`+strings.Join(rows, ",")+`]}`); code != 200 {
		x.t.Fatal(code, body)
	}
}

func change(table, id string, at int, device, data string) string {
	return fmt.Sprintf(`{"table":%q,"id":%q,"updatedAt":%d,"deviceId":%q,"data":%s}`, table, id, at, device, data)
}

func TestAnOlderAppsEditOfADayKeepsItsPlan(t *testing.T) {
	x := gym(t)
	x.put("workout_days", pullV2)
	// It renames the day, changes the order, gives lat a third set and adds an exercise. It knows nothing of version 2.
	x.put("workout_days", `{"id":"pull","name":"Back","order":3,"exercises":[{"exerciseId":"press","sets":2},{"exerciseId":"row","sets":1},{"exerciseId":"lat","sets":3}]}`)
	want(t, x.row("workout_days", "pull"), `{"v":2,"id":"pull","name":"Back","order":3,"minutes":45,"shortMinutes":20,"when":"1","home":[{"exerciseId":"row","sets":4}],"exercises":[
		{"exerciseId":"press","sets":2},
		{"exerciseId":"row","sets":1,"move":150,"plan":[{"kind":"work","weight":null,"reps":null,"rest":70,"short":true}]},
		{"exerciseId":"lat","sets":3,"plan":[{"kind":"warmup","weight":60,"reps":12,"rest":45},{"kind":"work","weight":130,"reps":8,"rest":100,"short":true}]}]}`)
	// The third set is planned like the last one said.
	x.at("wo")
	if a := x.answer("now", 150000); len(a.Exercises[2].Plan) != 3 || *a.Exercises[2].Plan[2].Weight != 130 {
		t.Error("the plan does not follow the number of sets:", asJSON(a.Exercises[2]))
	}
}

func TestAPairStaysWhileItsTwoExercisesStayTogether(t *testing.T) {
	x := gym(t)
	x.put("workout_days", pullV2)
	x.put("workout_days", `{"id":"pull","name":"Pull","order":0,"exercises":[{"exerciseId":"press","sets":2},{"exerciseId":"lat","sets":2},{"exerciseId":"row","sets":1}]}`)
	if e := x.row("workout_days", "pull")["exercises"].([]any)[1].(map[string]any); e["pair"] != true {
		t.Error("the pair is gone:", e)
	}
}

func TestAnAppThatKnowsVersion2CanTakeThingsOut(t *testing.T) {
	x := gym(t)
	x.put("workout_days", pullV2)
	plain := `{"v":2,"id":"pull","name":"Pull","order":0,"exercises":[{"exerciseId":"lat","sets":2}]}`
	x.put("workout_days", plain)
	want(t, x.row("workout_days", "pull"), plain)
}

func TestAPlanThatArrivesAfterAnOlderAppsEditIsNotLost(t *testing.T) {
	old := `{"id":"pull","name":"Back","order":0,"exercises":[{"exerciseId":"lat","sets":2},{"exerciseId":"row","sets":1}]}`
	both := strings.Replace(strings.Replace(pullV2, `"Pull"`, `"Back"`, 1), "\n\t", "", -1)
	t.Run("in two posts", func(t *testing.T) {
		x := gym(t)
		x.batch(change("workout_days", "pull", 2000, "tablet", old))
		x.batch(change("workout_days", "pull", 1000, "phone", pullV2))
		want(t, x.row("workout_days", "pull"), both)
	})
	t.Run("in one, either way round", func(t *testing.T) {
		x := gym(t)
		x.batch(change("workout_days", "pull", 1000, "phone", pullV2), change("workout_days", "pull", 2000, "tablet", old))
		want(t, x.row("workout_days", "pull"), both)
		y := gym(t)
		y.batch(change("workout_days", "pull", 2000, "tablet", old), change("workout_days", "pull", 1000, "phone", pullV2))
		want(t, y.row("workout_days", "pull"), both)
	})
}

func TestAnOlderRowThatComesLateChangesNothing(t *testing.T) {
	x := gym(t)
	x.batch(change("workout_days", "pull", 2000, "phone", pullV2))
	x.batch(change("workout_days", "pull", 1000, "tablet", `{"id":"pull","name":"Old","order":0,"exercises":[]}`))
	want(t, x.row("workout_days", "pull"), pullV2)
}

func TestAnOlderAppsWriteOfTheOtherRowsKeepsVersion2(t *testing.T) {
	x := gym(t)
	for _, c := range []struct{ table, id, v2, v1, want string }{
		{"exercises", "lat",
			`{"v":2,"id":"lat","name":"Lat pulldown","restSeconds":90,"weightStep":5,"note":"","count":"seconds","load":"helped","unit":"kg","sides":true,"muscles":["lats"],"helps":["biceps"],"lib":"Lat","places":{"gym":"Seat 4"}}`,
			`{"id":"lat","name":"Pulldown","restSeconds":80,"weightStep":5,"note":"","removed":true}`,
			`{"v":2,"id":"lat","name":"Pulldown","restSeconds":80,"weightStep":5,"note":"","removed":true,"count":"seconds","load":"helped","unit":"kg","sides":true,"muscles":["lats"],"helps":["biceps"],"lib":"Lat","places":{"gym":"Seat 4"}}`},
		{"workouts", "now:wo",
			`{"v":2,"id":"now:wo","runId":"now","stepId":"wo","dayId":"pull","startedAt":5,"finishedAt":null,"place":"home","short":true,"exercises":[{"exerciseId":"lat","sets":1,"plan":[{"kind":"work","weight":60,"reps":8,"rest":45}]}]}`,
			`{"id":"now:wo","runId":"now","stepId":"wo","dayId":"pull","startedAt":5,"finishedAt":9,"exercises":[{"exerciseId":"lat","sets":1,"skipped":true}]}`,
			`{"v":2,"id":"now:wo","runId":"now","stepId":"wo","dayId":"pull","startedAt":5,"finishedAt":9,"place":"home","short":true,"exercises":[{"exerciseId":"lat","sets":1,"skipped":true,"plan":[{"kind":"work","weight":60,"reps":8,"rest":45}]}]}`},
		{"sets", "now:wo:lat:1",
			`{"v":2,"id":"now:wo:lat:1","workoutId":"now:wo","exerciseId":"lat","number":1,"weight":60,"reps":8,"at":7,"rest":45,"kind":"warmup","left":2}`,
			`{"id":"now:wo:lat:1","workoutId":"now:wo","exerciseId":"lat","number":1,"weight":65,"reps":8,"at":7,"rest":45}`,
			`{"v":2,"id":"now:wo:lat:1","workoutId":"now:wo","exerciseId":"lat","number":1,"weight":65,"reps":8,"at":7,"rest":45,"kind":"warmup","left":2}`},
	} {
		x.put(c.table, c.v2)
		x.put(c.table, c.v1)
		t.Run(c.table, func(t *testing.T) { want(t, x.row(c.table, c.id), c.want) })
	}
}

func TestABadVersion2RowIsRefusedByName(t *testing.T) {
	x := gym(t)
	day := func(more string) string {
		return `{"v":2,"id":"d","name":"D","order":0,"exercises":[]` + more + `}`
	}
	entry := func(more string) string {
		return `{"v":2,"id":"d","name":"D","order":0,"exercises":[{"exerciseId":"lat","sets":1` + more + `}]}`
	}
	exercise := func(more string) string {
		return `{"v":2,"id":"e","name":"E","restSeconds":90,"weightStep":5,"note":""` + more + `}`
	}
	plan := func(rest string) string { return `{"id":"p","name":"P","start":null,"weeks":[]` + rest + `}` }
	for _, c := range []struct{ table, field, data string }{
		{"workout_days", "minutes", day(`,"minutes":0`)},
		{"workout_days", "shortMinutes", day(`,"shortMinutes":301`)},
		{"workout_days", "when", day(`,"when":"8"`)},
		{"workout_days", "home", day(`,"home":[{"exerciseId":"","sets":1}]`)},
		{"workout_days", "exercises", entry(`,"move":-1`)},
		{"workout_days", "exercises", entry(`,"plan":[]`)},
		{"workout_days", "exercises", entry(`,"plan":[{"kind":"cold","weight":5,"reps":5,"rest":5}]`)},
		{"workout_days", "exercises", entry(`,"plan":[{"kind":"work","weight":5.2,"reps":5,"rest":5}]`)},
		{"exercises", "count", exercise(`,"count":"miles"`)},
		{"exercises", "load", exercise(`,"load":"air"`)},
		{"exercises", "unit", exercise(`,"unit":"st"`)},
		{"exercises", "muscles", exercise(`,"muscles":["lats","lats"]`)},
		{"exercises", "helps", exercise(`,"helps":["wings"]`)},
		{"exercises", "places", exercise(`,"places":{"beach":"x"}`)},
		{"sets", "kind", `{"v":2,"id":"w:e:1","workoutId":"w","exerciseId":"e","number":1,"weight":5,"reps":5,"at":1,"rest":0,"kind":"cold"}`},
		{"sets", "left", `{"v":2,"id":"w:e:1","workoutId":"w","exerciseId":"e","number":1,"weight":5,"reps":5,"at":1,"rest":0,"left":4}`},
		{"workouts", "place", `{"v":2,"id":"r:s","runId":"r","stepId":"s","dayId":null,"startedAt":1,"finishedAt":null,"exercises":[],"place":"park"}`},
		{"workout_plans", "name", strings.Replace(plan(""), `"P"`, `""`, 1)},
		{"workout_plans", "start", strings.Replace(plan(""), `null`, `"2026-13-01"`, 1)},
		{"workout_plans", "weeks", strings.Replace(plan(""), `[]`, `[{"name":"1","days":["d","d"]}]`, 1)},
	} {
		if code, body := x.send(c.table, c.data); code != 422 || !strings.HasSuffix(body, ": "+c.field) {
			t.Error(c.table, c.field, "answered", code, body, "for", c.data)
		}
	}
	x.put("workout_plans", plan(""))
	if code, _ := x.do("POST", "/v1/changes", `{"changes":[`+change("workout_plans", "other", 1, "phone", plan(""))+`]}`); code != 422 {
		t.Error("a plan row under another id is stored")
	}
}

func TestTheAnswerCarriesThePlanThePairAndTheVersion(t *testing.T) {
	x := gym(t)
	x.put("workout_days", pullV2)
	x.at("wo")
	a := x.answer("now", 150000)
	want(t, a.Next, `{"exerciseId":"lat","number":1,"weight":60,"reps":12,"kind":"warmup"}`)
	if e := a.Exercises; !e[0].Pair || len(e[0].Plan) != 2 || e[1].Pair || *e[1].Move != 150 || a.Short || a.Place != "" {
		t.Error("not started:", asJSON(a))
	}
	// Started at home in the short version, with that version's list.
	x.put("workouts", `{"v":2,"id":"now:wo","runId":"now","stepId":"wo","dayId":"pull","startedAt":200000,"finishedAt":null,"place":"home","short":true,"exercises":[
		{"exerciseId":"lat","sets":2,"pair":true,"plan":[{"kind":"warmup","weight":60,"reps":12,"rest":45},{"kind":"work","weight":130,"reps":8,"rest":100}]},
		{"exerciseId":"row","sets":1,"plan":[{"kind":"work","weight":30,"reps":9,"rest":70}]}]}`)
	x.put("sets", `{"v":2,"id":"now:wo:lat:1","workoutId":"now:wo","exerciseId":"lat","number":1,"weight":60,"reps":12,"at":210000,"rest":45,"kind":"warmup","left":3}`)
	a = x.answer("now", 220000)
	if a.Place != "home" || !a.Short {
		t.Error("the version is missing:", asJSON(a))
	}
	want(t, a.Next, `{"exerciseId":"row","number":1,"weight":30,"reps":9}`) // they take turns
	want(t, a.Exercises[0].Today, `[{"number":1,"weight":60,"reps":12,"at":210000,"kind":"warmup","left":3}]`)
	if a.Exercises[0].Beaten {
		t.Error("a warm-up beat last time")
	}
}

// The day Pull says 45 minutes, its step 55.
func TestARunStartedByAnOlderAppGetsTheDaysLength(t *testing.T) {
	x := gym(t)
	x.put("workout_days", pullV2)
	run := func(id, more string) string {
		return fmt.Sprintf(`{"id":%q,"routineId":"g","date":"2026-12-31","startedAt":100000,"stepStartedAt":100000,"currentStepId":"eat"%s}`, id, more)
	}
	x.put("runs", run("new", ""))
	want(t, x.row("runs", "new")["lengths"], `{"wo":2700}`)
	// It stays still when the day is changed, and when the older app writes the run again.
	x.put("workout_days", strings.Replace(pullV2, `"minutes":45`, `"minutes":90`, 1))
	x.put("runs", run("new", `,"extraSeconds":120`))
	want(t, x.row("runs", "new")["lengths"], `{"wo":2700}`)
	// An app that knows them says so, also when there are none.
	x.put("runs", run("new", `,"lengths":{"wo":1200}`))
	want(t, x.row("runs", "new")["lengths"], `{"wo":1200}`)
	x.put("runs", run("none", `,"lengths":{}`))
	want(t, x.row("runs", "none")["lengths"], `{}`)
	// A run from before version 2, and one that is over, keep the steps' own.
	x.put("runs", run("now", ""))
	x.put("runs", run("over", `,"finishedAt":200000`))
	for _, id := range []string{"now", "over"} {
		if l, has := x.row("runs", id)["lengths"]; has {
			t.Error(id, "got", l)
		}
	}
}

func TestARoutineTheHubStartsLastsAsLongAsItsDay(t *testing.T) {
	x := gym(t)
	x.batch(change("runs", "now", 9e9, "phone", `{"id":"now","routineId":"g","startedAt":100000,"stepStartedAt":100000,"currentStepId":"eat","finishedAt":110000}`))
	x.put("workout_days", pullV2)
	x.put("routines", `{"id":"g","name":"Gym morning","color":"accent","mode":"timed","start":"auto"}`)
	x.put("schedules", `{"id":"s","routineId":"g","time":"07:00","days":[4],"alarm":false}`)
	at := time.Date(2026, 12, 31, 7, 0, 0, 0, time.UTC)
	reg := actions.NewRegistry()
	tr := routines.NewTriggers(routines.NewPlayer(x.s, actions.Routes(http.NewServeMux(), x.s, reg), feed.New(x.s, cards.NewRegistry()), nil, func() *time.Location { return time.UTC }))
	tr.Line(mirror.Line{Type: "tick", T: at.UnixMilli()})
	id := fmt.Sprintf("hub:sched:s:%d", at.UnixMilli())
	want(t, x.row("runs", id)["lengths"], `{"wo":2700}`)
	show, err := routines.Show(x.s, at)
	if err != nil || show == nil {
		t.Fatal(show, err)
	}
	if got := (show.GoalAt - at.UnixMilli()) / 1000; got != 600+2700+600 {
		t.Error("done after", got, "seconds, want 3900")
	}
}

func TestThePlanCallUsesTodaysLengthOrTheRunsOwn(t *testing.T) {
	x := gym(t)
	x.put("workout_days", pullV2)
	seconds := func(body string) (total int) {
		t.Helper()
		code, text := x.do("POST", "/v1/routines/g/plan", body)
		var p struct{ Steps []struct{ Seconds int } }
		if code != 200 || json.Unmarshal([]byte(text), &p) != nil {
			t.Fatal(code, text)
		}
		for _, s := range p.Steps {
			total += s.Seconds
		}
		return total
	}
	if got := seconds(`{"availableSeconds":9000}`); got != 3900 {
		t.Error("today:", got)
	}
	if got := seconds(`{"availableSeconds":9000,"runId":"now"}`); got != 4500 { // it started before the day had a length
		t.Error("the run's own:", got)
	}
	if code, _ := x.do("POST", "/v1/routines/g/plan", `{"availableSeconds":9000,"runId":"nope"}`); code != 404 {
		t.Error("no such run answered", code)
	}
	if _, text := x.do("GET", "/v1/routines", ""); !strings.Contains(text, `"lengths":{"wo":2700}`) {
		t.Error("GET /v1/routines has no lengths:", text)
	}
	x.put("schedules", `{"id":"s","routineId":"g","time":"07:00","days":[1,2,3,4,5,6,7],"alarm":false}`)
	if c := routines.Cards(x.s)(time.Now())[0]; len(c.Items) != 1 || c.Items[0].Value != "65 min" {
		t.Error("today's card:", asJSON(c))
	}
}
