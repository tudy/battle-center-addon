package watch

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/routines"
)

// fakeHouse is a Home Assistant mirror with fixed states, for the fields that read one.
type fakeHouse struct{ ents []mirror.Entity }

func (f fakeHouse) Entities() ([]mirror.Entity, bool, int64) { return f.ents, false, 0 }
func (f fakeHouse) TimeZone() *time.Location                 { return time.UTC }
func (f fakeHouse) Subscribe(func(mirror.Line))              {}

var today = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

// row is one change: table, id and the data it holds.
type row struct {
	table, id string
	data      any
}

func fieldStore(t *testing.T, rows ...row) *store.Store {
	t.Helper()
	s := open(t)
	var cs []store.Change
	for _, r := range rows {
		b, err := json.Marshal(r.data)
		if err != nil {
			t.Fatal(err)
		}
		cs = append(cs, store.Change{Table: r.table, ID: r.id, UpdatedAt: 1, DeviceID: "test", Data: b})
	}
	if _, err := s.Add(cs); err != nil {
		t.Fatal(err)
	}
	return s
}

func run(id, date string, finished bool) row {
	r := routines.Run{ID: id, RoutineID: "shower", Date: date, StartedAt: 1}
	if finished {
		at := int64(2)
		r.FinishedAt = &at
	}
	return row{"runs", id, r}
}

func TestNextTaskSkipsDoneAndUndated(t *testing.T) {
	s := fieldStore(t,
		row{"tasks", "a", map[string]any{"title": "Bins", "due": 2000.0}},
		row{"tasks", "b", map[string]any{"title": "Post", "due": 1000.0}},
		row{"tasks", "c", map[string]any{"title": "Someday"}},
		row{"completions", "x", map[string]any{"taskId": "b", "at": 5}},
	)
	got, err := openTask(s)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.ID != "a" || got.Title != "Bins" || got.DueAt != 2000 {
		t.Fatalf("next task = %+v; want task a (Bins, due 2000)", got)
	}
}

func TestStreakBreaksAfterMissedDay(t *testing.T) {
	s := fieldStore(t,
		run("r1", "2026-12-16", true),
		run("r2", "2026-12-15", true),
		run("r3", "2026-12-14", true),
		run("r4", "2026-12-12", true), // 2026-12-13 is missed: the streak stops at 14th
		run("r5", "2026-12-11", false),
	)
	days, err := finishedDays(s)
	if err != nil {
		t.Fatal(err)
	}
	if n := streak(days, today); n != 3 {
		t.Fatalf("streak = %d; want 3", n)
	}
}

func TestStreakCountsYesterdayWhenTodayIsOpen(t *testing.T) {
	s := fieldStore(t, run("r1", "2026-12-15", true), run("r2", "2026-12-14", true))
	days, _ := finishedDays(s)
	if n := streak(days, today); n != 2 {
		t.Fatalf("streak = %d; want 2 (today has no run yet)", n)
	}
}

func TestFillWithoutMirrorGivesNullWeather(t *testing.T) {
	s := fieldStore(t)
	var snap snapshot
	if err := fill(&snap, s, nil, today.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if snap.Weather != nil {
		t.Fatalf("weather = %+v; want null without a mirror", snap.Weather)
	}
	if snap.Parcels.Count != 0 || snap.Home.Summary != "0 lights on, Home" {
		t.Fatalf("parcels %d, home %q; want 0 and \"0 lights on, Home\"", snap.Parcels.Count, snap.Home.Summary)
	}
}

func TestFillReadsWeatherAndHomeLine(t *testing.T) {
	s := fieldStore(t, row{"mode", "mode", map[string]any{"mode": "away"}})
	house := fakeHouse{ents: []mirror.Entity{
		{EntityID: "light.kitchen", State: "on"},
		{EntityID: "light.desk", State: "off"},
		{EntityID: "light.hall", State: "on"},
		{EntityID: "weather.home", State: "cloudy", Attributes: map[string]any{"temperature": -3.5}},
	}}
	var snap snapshot
	if err := fill(&snap, s, house, today.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if snap.Weather == nil || snap.Weather.Temp != -3.5 || snap.Weather.Summary != "cloudy" {
		t.Fatalf("weather = %+v; want -3.5 cloudy", snap.Weather)
	}
	if snap.Home.Summary != "2 lights on, Away" {
		t.Fatalf("home = %q; want \"2 lights on, Away\"", snap.Home.Summary)
	}
}
