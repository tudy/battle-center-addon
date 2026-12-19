package routines

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
)

// setup opens a store in a temp file (never the real hub data) and the module's routes on a mux.
func setup(t *testing.T) (*store.Store, *http.ServeMux) {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	mux := http.NewServeMux()
	Routes(mux, s, nil)
	return s, mux
}

// put writes one row the way POST /v1/changes does, through the store.
func put(t *testing.T, s *store.Store, tbl, id string, data map[string]any) {
	t.Helper()
	b, _ := json.Marshal(data)
	if _, err := s.Add([]store.Change{{Table: tbl, ID: id, UpdatedAt: 1, DeviceID: "test", Data: b}}); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, mux *http.ServeMux, method, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewBufferString(body)))
	return w
}

// addRoutine writes a routine with three steps (given out of order), a schedule and a finished run.
func addRoutine(t *testing.T, s *store.Store) {
	put(t, s, "routines", "r1", map[string]any{"id": "r1", "name": "Morning", "color": "accent", "mode": "timed", "leaveBy": "08:00", "owner": "tudy"})
	put(t, s, "steps", "s1", map[string]any{"id": "s1", "routineId": "r1", "order": 0, "name": "Water", "seconds": 60, "minSeconds": 30})
	put(t, s, "steps", "s2", map[string]any{"id": "s2", "routineId": "r1", "order": 2, "name": "Stretch", "seconds": 120, "minSeconds": 60, "optional": true})
	put(t, s, "steps", "s3", map[string]any{"id": "s3", "routineId": "r1", "order": 1, "name": "Dress", "seconds": 90, "minSeconds": 90})
	put(t, s, "schedules", "sc1", map[string]any{"id": "sc1", "routineId": "r1", "time": "07:00", "days": []int{1, 2, 3, 4, 5}, "alarm": true})
	put(t, s, "runs", "run0", map[string]any{"id": "run0", "routineId": "r1", "startedAt": 1000, "finishedAt": 2000})
}

func TestListAndPlan(t *testing.T) {
	s, mux := setup(t)
	addRoutine(t, s)

	w := get(t, mux, "GET", "/v1/routines", "")
	if w.Code != 200 {
		t.Fatalf("GET /v1/routines: %d %s", w.Code, w.Body)
	}
	var list []struct {
		Routine struct {
			ID string `json:"id"`
		} `json:"routine"`
		Steps []struct {
			Name  string `json:"name"`
			Order int    `json:"order"`
		} `json:"steps"`
		Schedules []struct {
			ID string `json:"id"`
		} `json:"schedules"`
		LastRun *struct {
			ID string `json:"id"`
		} `json:"lastRun"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Routine.ID != "r1" || len(list[0].Schedules) != 1 || list[0].LastRun == nil || list[0].LastRun.ID != "run0" {
		t.Fatalf("list wrong: %s", w.Body)
	}
	var names []string
	for _, st := range list[0].Steps {
		names = append(names, st.Name)
	}
	if want := []string{"Water", "Dress", "Stretch"}; len(names) != 3 || names[0] != want[0] || names[1] != want[1] || names[2] != want[2] {
		t.Fatalf("steps not sorted by order: %v", names)
	}

	// Leave-by path: 200 s available, so the optional Stretch step is dropped and nothing is trimmed.
	w = get(t, mux, "POST", "/v1/routines/r1/plan", `{"leaveByAt":1200000,"now":1000000}`)
	var fit struct {
		Steps []struct {
			ID      string `json:"id"`
			Seconds int    `json:"seconds"`
			Dropped bool   `json:"dropped"`
		} `json:"steps"`
		ShortSeconds int `json:"shortSeconds"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &fit); err != nil || w.Code != 200 {
		t.Fatalf("plan: %d %s", w.Code, w.Body)
	}
	got := map[string]int{}
	for _, st := range fit.Steps {
		got[st.ID] = st.Seconds
		if st.Dropped != (st.ID == "s2") {
			t.Fatalf("only s2 should drop: %s", w.Body)
		}
	}
	if got["s1"] != 60 || got["s3"] != 90 || fit.ShortSeconds != 0 {
		t.Fatalf("leave-by plan wrong: %s", w.Body)
	}

	// Available-seconds path: 100 s is short, so steps are trimmed to their minimums and 20 s is short.
	w = get(t, mux, "POST", "/v1/routines/r1/plan", `{"availableSeconds":100}`)
	if err := json.Unmarshal(w.Body.Bytes(), &fit); err != nil || w.Code != 200 {
		t.Fatalf("plan: %d %s", w.Code, w.Body)
	}
	got = map[string]int{}
	for _, st := range fit.Steps {
		got[st.ID] = st.Seconds
	}
	if got["s1"] != 30 || got["s3"] != 90 || fit.ShortSeconds != 20 {
		t.Fatalf("available plan wrong: %s", w.Body)
	}

	if w = get(t, mux, "POST", "/v1/routines/nope/plan", `{"availableSeconds":100}`); w.Code != 404 {
		t.Fatalf("unknown routine: want 404, got %d", w.Code)
	}
}

func TestCurrentRun(t *testing.T) {
	s, mux := setup(t)
	if w := get(t, mux, "GET", "/v1/routines/current", ""); w.Body.String() != "null\n" {
		t.Fatalf("no run: want null, got %s", w.Body)
	}

	const now = int64(10_000_000)
	put(t, s, "routines", "r1", map[string]any{"id": "r1", "name": "Morning", "mode": "timed", "owner": "tudy"})
	put(t, s, "steps", "a", map[string]any{"id": "a", "routineId": "r1", "order": 0, "name": "Shower", "emoji": "🚿", "seconds": 60, "minSeconds": 30})
	put(t, s, "steps", "b", map[string]any{"id": "b", "routineId": "r1", "order": 1, "seconds": 120, "minSeconds": 120})
	put(t, s, "steps", "c", map[string]any{"id": "c", "routineId": "r1", "order": 2, "seconds": 90, "minSeconds": 90})
	// Started 60 s ago, 30 s into step a; 270 s of plan and leave-by 300 s from now.
	put(t, s, "runs", "run1", map[string]any{
		"id": "run1", "routineId": "r1", "startedAt": now - 60_000, "abandoned": false,
		"availableSeconds": 270, "leaveByAt": now + 300_000, "currentStepId": "a", "stepStartedAt": now - 30_000,
		"pausedSeconds": 0, "extraSeconds": 0,
	})
	sn, err := read(s)
	if err != nil {
		t.Fatal(err)
	}
	c := currentAt(sn, now)
	if c == nil || c.ID != "run1" {
		t.Fatalf("want run1, got %+v", c)
	}
	if c.StepName != "Shower" || c.StepEmoji != "🚿" {
		t.Fatalf("step: want Shower 🚿, got %q %q", c.StepName, c.StepEmoji)
	}
	if c.RemainingSeconds != 30 {
		t.Fatalf("remaining: want 30, got %d", c.RemainingSeconds)
	}
	if c.EtaAt != now+240_000 {
		t.Fatalf("etaAt: want %d, got %d", now+240_000, c.EtaAt)
	}
	if c.SlackSeconds == nil || *c.SlackSeconds != 60 {
		t.Fatalf("slack: want 60, got %v", c.SlackSeconds)
	}
}

// RL6: phones before the fix sent steps.actions and schedules.days as JSON text; one such row broke GET /v1/routines.
func TestRoutinesReadsTextLists(t *testing.T) {
	s, mux := setup(t)
	put(t, s, "routines", "r1", map[string]any{"id": "r1", "name": "Morning", "color": "accent", "mode": "timed", "owner": "tudy"})
	put(t, s, "steps", "s1", map[string]any{"id": "s1", "routineId": "r1", "order": 0, "name": "Brush", "seconds": 60, "minSeconds": 60, "actions": `[{"phase":"start","kind":"open","args":{}}]`})
	put(t, s, "schedules", "c1", map[string]any{"id": "c1", "routineId": "r1", "time": "07:00", "days": "[1,2]"})
	if w := get(t, mux, "GET", "/v1/routines", ""); w.Code != http.StatusOK {
		t.Fatalf("GET /v1/routines = %d %s", w.Code, w.Body)
	}
	sn, err := read(s)
	if err != nil || len(sn.steps[0].Actions) != 1 || len(sn.schedules[0].Days) != 2 {
		t.Fatalf("read = %+v, %v", sn, err)
	}
}
