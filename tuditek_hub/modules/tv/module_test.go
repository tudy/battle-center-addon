package tv

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	hubsync "github.com/tudy/tuditek-hub/core/sync"
)

type house struct{ e []mirror.Entity }

func (h house) Entities() ([]mirror.Entity, bool, int64) { return h.e, false, 0 }
func (house) TimeZone() *time.Location                   { return time.UTC }

type hub struct {
	t   *testing.T
	s   *store.Store
	h   http.Handler
	n   int64
	who hubsync.Viewer
}

func start(t *testing.T) *hub {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	x := &hub{t: t, s: s, who: hubsync.Viewer{Household: true}}
	mux := http.NewServeMux()
	Routes(mux, s, house{[]mirror.Entity{{EntityID: "weather.home", State: "snowy", Attributes: map[string]any{"temperature": -3.0, "temperature_unit": "°C", "wind_speed": 20.0, "wind_speed_unit": "km/h"}}}},
		func(*http.Request) hubsync.Viewer { return x.who })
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
	if a := x.get(); a.Run != nil || a.Tasks == nil || len(a.Tasks) != 0 || a.Weather == nil || a.Weather.Condition != "snowy" || math.Round(*a.Weather.Feels) != -9 {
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
	if a.Run == nil || a.Run.At != 0 || a.Run.Name != "Morning" || a.Run.Steps[1].Emoji != "🚿" || a.Run.GoalAt != begun+600_000 {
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

// The TV's page is a file on the TV, so its browser asks first; that question carries no key and must be answered.
func TestTheTVMayAskFromItsOwnFile(t *testing.T) {
	h := Open(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "unauthorized", 401) }))
	for _, c := range []struct {
		method, path string
		code         int
		open         string
	}{{"OPTIONS", path, 204, "*"}, {"GET", path, 401, "*"}, {"OPTIONS", "/v1/changes", 401, ""}} {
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
