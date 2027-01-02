package tasks

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
)

// Friday 25 December 2026, 9:00 in Toronto. Each case is one task beside what the phone's Today says of it.
func TestToday(t *testing.T) {
	zone, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Skip(err)
	}
	nine := time.Date(2026, 12, 25, 9, 0, 0, 0, zone)
	for _, c := range []struct{ name, task, ticks, want string }{
		{"due today", `"date":"2026-12-25","time":"09:30"`, "", "X 09:30 0"},
		{"no date is a task of today", ``, "", "X  0"},
		{"two days late", `"date":"2026-12-23"`, "", "X  2"},
		{"tomorrow", `"date":"2026-12-26"`, "", ""},
		{"done", `"date":"2026-12-25","done":true`, "", ""},
		{"ticked today, its row not moved yet", `"date":"2026-12-25","recurrence":"daily"`, "2026-12-25T08:00", ""},
		{"a habit let go by", `"date":"2026-12-24","recurrence":"daily"`, "2026-12-23T08:00", "X  1"},
		{"done yesterday in a routine, its row not moved", `"date":"2026-12-22","recurrence":"daily"`, "2026-12-24T08:00", "X  0"},
		{"every third day, done in a routine", `"date":"2026-12-22","recurrence":"every:3"`, "2026-12-24T08:00", ""},
		{"three times a week is never late", `"date":"2026-12-21","recurrence":"times:3"`, "2026-12-21T08:00 2026-12-22T08:00", "X  0"},
		{"three times a week, all done", `"date":"2026-12-24","recurrence":"times:3"`, "2026-12-21T08:00 2026-12-22T08:00 2026-12-23T08:00", ""},
		{"unknown repeat reads as none", `"date":"2026-12-25","recurrence":"moonly","done":true`, "", ""},
		{"a routine's own habit", `"id":"skipped","date":"2026-12-25"`, "", ""},
		{"a sub-task", `"date":"2026-12-25","parentId":"p"`, "", ""},
	} {
		s := open(t)
		id := "x"
		if strings.Contains(c.task, `"skipped"`) {
			id = "skipped"
		}
		task := `{"id":"x","title":"X"`
		if c.task != "" {
			task += "," + c.task
		}
		raw := []json.RawMessage{json.RawMessage(task + "}"), json.RawMessage(`{"id":"p","title":"Parent","date":"2027-01-01"}`), json.RawMessage(`{"oops":1}`)}
		for i, at := range strings.Fields(c.ticks) {
			d, _ := time.ParseInLocation("2006-01-02T15:04", at, zone)
			add(t, s, "completions", fmt.Sprint("c", i), fmt.Sprintf(`{"taskId":%q,"at":%d}`, id, d.UnixMilli()))
		}
		if got := words(t, s, raw, nine); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTodayOrderPauseAndNight(t *testing.T) {
	s := open(t)
	raw := []json.RawMessage{}
	for _, r := range []string{
		`{"id":"a","title":"Any time","date":"2026-12-25"}`, `{"id":"b","title":"Noon","date":"2026-12-25","time":"12:00"}`,
		`{"id":"c","title":"Morning","date":"2026-12-25","time":"08:00"}`, `{"id":"d","title":"Old","date":"2026-12-20"}`, `{"id":"e","title":"Newer","date":"2026-12-24","time":"07:00"}`,
	} {
		raw = append(raw, json.RawMessage(r))
	}
	nine := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	if got := words(t, s, raw, nine); got != "Old  5, Newer 07:00 1, Morning 08:00 0, Noon 12:00 0, Any time  0" {
		t.Error("order:", got)
	}
	// All habits rest until the 24th: one due on the 22nd waits for its first day after that. A one-off does not rest.
	add(t, s, "pauses", "p", `{"from":"2026-12-22","to":"2026-12-23"}`)
	raw = []json.RawMessage{json.RawMessage(`{"id":"a","title":"Habit","date":"2026-12-22","recurrence":"daily"}`), json.RawMessage(`{"id":"b","title":"Monday","date":"2026-12-21","recurrence":"weekly:MONDAY"}`),
		json.RawMessage(`{"id":"c","title":"Once","date":"2026-12-22"}`)}
	if got := words(t, s, raw, nine); got != "Once  3, Habit  1" {
		t.Error("pause:", got)
	}
	// "Day ends at" 3: at 1 at night it is still the day before.
	add(t, s, "prefs", "dayEndsAt", `{"id":"dayEndsAt","value":3,"shared":true}`)
	raw = []json.RawMessage{json.RawMessage(`{"id":"a","title":"Yesterday's","date":"2026-12-24"}`), json.RawMessage(`{"id":"b","title":"Today's","date":"2026-12-25"}`)}
	if got := words(t, s, raw, nine.Add(-8*time.Hour)); got != "Yesterday's  0" {
		t.Error("night:", got)
	}
}

func open(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func add(t *testing.T, s *store.Store, table, id, data string) {
	t.Helper()
	if _, err := s.Add([]store.Change{{Table: table, ID: id, UpdatedAt: 1, DeviceID: "test", Data: json.RawMessage(data)}}); err != nil {
		t.Fatal(err)
	}
}

func words(t *testing.T, s *store.Store, raw []json.RawMessage, now time.Time) string {
	t.Helper()
	due, err := Today(s, raw, now, map[string]bool{"skipped": true})
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, d := range due {
		out = append(out, fmt.Sprintf("%s %s %d", d.Title, d.Time, d.DaysLate))
	}
	return strings.Join(out, ", ")
}

// Ticked at 22:00 on the 24th in Vancouver, which is the 25th at home: it counts for the 24th, so the 25th is still to do.
func TestTodayCountsATickWhereItWasMade(t *testing.T) {
	zone, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Skip(err)
	}
	s := open(t)
	raw := []json.RawMessage{json.RawMessage(`{"id":"x","title":"X","date":"2026-12-24","recurrence":"daily"}`)}
	at := time.Date(2026, 12, 25, 1, 0, 0, 0, zone)
	add(t, s, "completions", "c", fmt.Sprintf(`{"taskId":"x","at":%d,"local":"2026-12-24T22:00"}`, at.UnixMilli()))
	if got := words(t, s, raw, time.Date(2026, 12, 25, 9, 0, 0, 0, zone)); got != "X  0" {
		t.Errorf("got %q, want it due today", got)
	}
}
