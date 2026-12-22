package tasks

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/store"
)

// fixture: a store with one task whose start action and end action both turn a light on, and a door that counts light runs.
func fixture(t *testing.T) (*store.Store, *actions.Door, *int) {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	runs := 0
	reg := actions.NewRegistry()
	reg.Register("light", "hub", true, func(json.RawMessage) error { runs++; return nil })
	Register(reg, s)
	d := actions.Routes(http.NewServeMux(), s, reg)
	task := `{"id":"vit","title":"Vitamins","actions":[{"phase":"start","kind":"light","args":{}},{"phase":"end","kind":"light","args":{"light":"bath"}}]}`
	if _, err := s.Add([]store.Change{{Table: "tasks", ID: "vit", UpdatedAt: 1, DeviceID: "hub", Data: json.RawMessage(task)}}); err != nil {
		t.Fatal(err)
	}
	return s, d, &runs
}

func now() int64 { return time.Now().UnixMilli() }

func TestFreshTickRunsEndActionsOnce(t *testing.T) {
	s, d, runs := fixture(t)
	c := completion{TaskID: "vit", At: now()}
	if err := RunEnd(s, d, "r1:s1:vit", c); err != nil {
		t.Fatal(err)
	}
	if err := RunEnd(s, d, "r1:s1:vit", c); err != nil { // a replay of the same tick
		t.Fatal(err)
	}
	if *runs != 1 {
		t.Fatalf("end action ran %d times, want 1 (the start action must not run)", *runs)
	}
}

func TestOldTickNeverRuns(t *testing.T) {
	s, d, runs := fixture(t)
	if err := RunEnd(s, d, "r0:s1:vit", completion{TaskID: "vit", At: now() - 200_000}); err != nil {
		t.Fatal(err)
	}
	if *runs != 0 {
		t.Fatalf("old tick ran %d times", *runs)
	}
}

func TestTaskCompleteAddsOnceAndIgnoresRepeat(t *testing.T) {
	s, d, _ := fixture(t)
	args := json.RawMessage(`{"id":"r1:s1:vit","taskId":"vit"}`)
	if st, _ := d.Submit("k1", "task.complete", args, now(), "phone"); st != "done" {
		t.Fatalf("first tick: %s", st)
	}
	if st, _ := d.Submit("k2", "task.complete", args, now(), "phone"); st != "done" {
		t.Fatalf("repeat under a new key: %s", st)
	}
	added, err := Complete(s, "r1:s1:vit", completion{TaskID: "vit", At: now()}, "hub")
	if err != nil || added {
		t.Fatalf("repeat id added a row: added=%v err=%v", added, err)
	}
}

// contract/tasks rule 6: a tick adds a completions row and never writes the task, so the BCP0h fields stay.
func TestTaskCompleteLeavesTheTaskAlone(t *testing.T) {
	s, d, _ := fixture(t)
	gym := `{"id":"gym","title":"Gym","recurrence":"times:3","priority":1,"listId":"l1","parentId":"vit","order":2}`
	if _, err := s.Add([]store.Change{{Table: "tasks", ID: "gym", UpdatedAt: 2, DeviceID: "phone", Data: json.RawMessage(gym)}}); err != nil {
		t.Fatal(err)
	}
	if st, _ := d.Submit("k1", "task.complete", json.RawMessage(`{"id":"r1:s1:gym","taskId":"gym"}`), now(), "phone"); st != "done" {
		t.Fatalf("tick: %s", st)
	}
	if added, err := s.Seen("completions", "r1:s1:gym", 0); err != nil || !added {
		t.Fatalf("the tick was not stored: %v %v", added, err)
	}
	cs, _, err := s.Since(0)
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, c := range cs {
		if c.Table == "tasks" && c.ID == "gym" {
			rows = append(rows, string(c.Data))
		}
	}
	if len(rows) != 1 || rows[0] != gym {
		t.Fatalf("after the tick the task is %q, want only the row as sent", rows)
	}
}

func TestWatchRunsEndActionsOnlyWhenAccepted(t *testing.T) {
	s, d, runs := fixture(t)
	ms := strconv.FormatInt(now(), 10)
	body := `{"changes":[{"table":"completions","id":"r2:s1:vit","updatedAt":` + ms + `,"deviceId":"phone","deleted":false,"data":{"taskId":"vit","at":` + ms + `}}]}`
	post := func(code int) {
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.ReadAll(r.Body)
			w.WriteHeader(code)
		})
		req := httptest.NewRequest("POST", "/v1/changes", strings.NewReader(body))
		Watch(next, s, d).ServeHTTP(httptest.NewRecorder(), req)
	}
	post(http.StatusUnauthorized)
	if *runs != 0 {
		t.Fatalf("refused post ran actions: %d", *runs)
	}
	post(http.StatusOK)
	if *runs != 1 {
		t.Fatalf("accepted post ran %d times, want 1", *runs)
	}
}
