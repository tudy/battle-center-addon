package routines

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	hubsync "github.com/tudy/tuditek-hub/core/sync"
)

type fakeHouse []mirror.Entity

func (f fakeHouse) Entities() ([]mirror.Entity, bool, int64) { return f, false, 0 }

var house = fakeHouse{
	{EntityID: "person.sam", State: "home", Attributes: map[string]any{"friendly_name": "Sam"}},
	{EntityID: "sun.sun", State: "above_horizon"},
	{EntityID: "binary_sensor.washer", State: "on"},
	{EntityID: "calendar.holidays", State: "on", Attributes: map[string]any{"friendly_name": "Holidays"}},
}

func TestListHasStartsAndSkipToday(t *testing.T) {
	s, _ := setup(t)
	mux := http.NewServeMux()
	Routes(mux, s, house)
	put(t, s, "routines", "a", map[string]any{"id": "a", "name": "A", "skipCalendar": "calendar.holidays"})
	put(t, s, "routines", "b", map[string]any{"id": "b", "name": "B"})
	put(t, s, "routine_starts", "s1", map[string]any{"id": "s1", "routineId": "a", "kind": "sun", "args": map[string]string{"event": "sunset"}})
	var got []routineView
	if err := json.Unmarshal(get(t, mux, "GET", "/v1/routines", "").Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || len(got[0].Starts) != 1 || !got[0].SkipToday || got[1].SkipToday || got[1].Starts == nil || len(got[1].Starts) != 0 {
		t.Errorf("list = %+v, want a: 1 start, skipToday; b: [] and not skipToday", got)
	}
	// A deleted start is left out.
	s.Add([]store.Change{{Table: startsTable, ID: "s1", UpdatedAt: 2, DeviceID: "t", Deleted: true}})
	json.Unmarshal(get(t, mux, "GET", "/v1/routines", "").Body.Bytes(), &got)
	if len(got[0].Starts) != 0 {
		t.Errorf("deleted start still listed: %+v", got[0].Starts)
	}
}

func TestSources(t *testing.T) {
	s, _ := setup(t)
	mux := http.NewServeMux()
	Routes(mux, s, house)
	var got sources
	json.Unmarshal(get(t, mux, "GET", "/v1/routines/sources", "").Body.Bytes(), &got)
	if len(got.People) != 1 || got.People[0].Name != "Sam" || !got.Sun || len(got.Entities) != 1 || len(got.Calendars) != 1 || got.Calendars[0].Name != "Holidays" {
		t.Errorf("sources = %+v", got)
	}
	var none sources
	m2 := http.NewServeMux()
	Routes(m2, s, nil) // no house: empty lists, not null
	if b := get(t, m2, "GET", "/v1/routines/sources", "").Body.String(); !strings.Contains(b, `"people":[]`) {
		t.Errorf("no house: %s", b)
	}
	_ = none
}

// An invalid routines, steps or routine_starts row is refused with 400 and the rule's text; nothing is stored.
func TestSyncRefusesInvalidRows(t *testing.T) {
	s, _ := setup(t)
	srv := httptest.NewServer(hubsync.Routes(http.NewServeMux(), s, "tok", "", nil, nil))
	defer srv.Close()
	post := func(table, id, data string) (int, string) {
		body := `{"changes":[{"table":"` + table + `","id":"` + id + `","updatedAt":1,"deviceId":"d","data":` + data + `}]}`
		req, _ := http.NewRequest("POST", srv.URL+"/v1/changes", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b := make([]byte, 200)
		n, _ := r.Body.Read(b)
		return r.StatusCode, string(b[:n])
	}
	for _, c := range []struct{ table, data, rule string }{
		{startsTable, `{"id":"s","routineId":"r","kind":"time","args":{}}`, "kind"},
		{"steps", `{"id":"x","routineId":"r","kind":"breathe"}`, "breath"},
		{"routines", `{"id":"r","name":"R","start":"now"}`, "start"},
	} {
		code, msg := post(c.table, "x", c.data)
		if code != 400 || !strings.HasSuffix(strings.TrimSpace(msg), c.rule) {
			t.Errorf("%s: got %d %q, want 400 ending %q", c.table, code, msg, c.rule)
		}
	}
	if code, msg := post(startsTable, "s", `{"id":"s","routineId":"r","kind":"sun","args":{"event":"sunset"}}`); code != 200 {
		t.Errorf("valid start: %d %s", code, msg)
	}
	if rows, _ := load[Start](s, startsTable); len(rows) != 1 {
		t.Errorf("stored starts = %d, want only the valid one", len(rows))
	}
}

// A schedule time of an auto routine starts it once, on its days; an ask routine, another day or another minute starts nothing.
func TestScheduleAutoStart(t *testing.T) {
	r := newRig(t)
	r.put(t, "routines", "auto", map[string]any{"id": "auto", "name": "Morning", "start": "auto"})
	r.put(t, "routines", "ask", map[string]any{"id": "ask", "name": "Evening"})
	for _, id := range []string{"auto", "ask"} {
		r.put(t, "steps", "s-"+id, map[string]any{"id": "s-" + id, "routineId": id, "order": 1, "name": "Go", "seconds": 60,
			"actions": []any{map[string]any{"phase": "start", "kind": "ha.service", "args": map[string]any{"domain": "light", "service": "turn_on", "entityId": []string{"light.hall"}, "data": map[string]any{}}}}})
		r.put(t, "schedules", "sc-"+id, map[string]any{"id": "sc-" + id, "routineId": id, "time": "07:30", "days": []int{4}}) // Thursday
	}
	thu := time.Date(2026, 12, 17, 7, 30, 0, 0, time.UTC).UnixMilli()
	tick := func(at int64) { r.tr.Line(mirror.Line{Type: "tick", T: at}) }
	tick(thu - 60000)     // 07:29
	tick(thu + 24*3600e3) // Friday 07:30
	tick(thu)
	tick(thu + 30000) // the same minute again
	runs, _ := load[Run](r.s, "runs")
	if len(runs) != 1 || runs[0].RoutineID != "auto" || runs[0].Device != "hub" {
		t.Fatalf("runs = %+v, want one hub run of auto", runs)
	}
	if len(r.calls) != 1 || !strings.Contains(r.calls[0], "light.hall") {
		t.Errorf("door calls = %v, want one", r.calls)
	}
}
