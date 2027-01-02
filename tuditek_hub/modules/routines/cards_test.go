package routines

import (
	"testing"
	"time"
)

func p64(v int64) *int64 { return &v }

// monday is 14 Dec 2026 (a Monday), 07:00 local: the run below started 48 s ago.
var monday = time.Date(2026, 12, 14, 7, 0, 0, 0, time.Local)

func TestTodayListsTodaysRoutinesWithTimeAndMinutes(t *testing.T) {
	today := isoDay(monday)
	other := today%7 + 1
	sn := snapshot{
		routines: []Routine{{ID: "shower", Name: "Shower"}, {ID: "night", Name: "Night"}},
		steps: []Step{
			{ID: "s1", RoutineID: "shower", Order: 0, Seconds: 300},
			{ID: "s2", RoutineID: "shower", Order: 1, Seconds: 120},
			{ID: "s3", RoutineID: "night", Order: 0, Seconds: 600},
		},
		schedules: []Schedule{
			{ID: "a", RoutineID: "shower", Time: "07:00", Days: []int{today}},
			{ID: "b", RoutineID: "night", Time: "21:30", Days: []int{other}},
		},
	}
	cs := cardsAt(sn, monday)
	if len(cs) != 1 {
		t.Fatalf("no run and one routine due: want 1 card (Today), got %d", len(cs))
	}
	c := cs[0]
	if c.ID != "routines-today" || c.Kind != "list" || c.Lane != "today" {
		t.Fatalf("today card: got id %q kind %q lane %q", c.ID, c.Kind, c.Lane)
	}
	if len(c.Items) != 1 || c.Items[0].Label != "07:00  Shower" || c.Items[0].Value != "7 min" {
		t.Fatalf("today items: got %+v", c.Items)
	}
}

func TestNowCardShowsLeftAheadAndETA(t *testing.T) {
	ms := monday.UnixMilli()
	leave := ms + 402*1000 // 90 s more than the 312 s still to go
	first := "s1"
	sn := snapshot{
		routines: []Routine{{ID: "shower", Name: "Shower"}},
		steps: []Step{
			{ID: "s1", RoutineID: "shower", Order: 0, Seconds: 300},
			{ID: "s2", RoutineID: "shower", Order: 1, Seconds: 60},
		},
		runs: []Run{{
			ID: "r1", RoutineID: "shower", StartedAt: ms - 48000, StepStartedAt: ms - 48000,
			CurrentStepID: &first, LeaveByAt: p64(leave),
		}},
	}
	cs := cardsAt(sn, monday)
	if len(cs) != 2 {
		t.Fatalf("want Today and the run now, got %d cards", len(cs))
	}
	c := cs[1]
	if c.ID != "routine-now" || c.Kind != "control" {
		t.Fatalf("want a control card for the run now, got id %q kind %q", c.ID, c.Kind)
	}
	want := "4:12 left · +1:30 ahead · ETA " + monday.Add(312*time.Second).Format("15:04")
	if c.Title != "Shower" || c.Body != want {
		t.Fatalf("now card: got title %q body %q, want body %q", c.Title, c.Body, want)
	}
}

func TestLogShowsPlannedAndActualForFinishedRuns(t *testing.T) {
	ms := monday.UnixMilli()
	sn := snapshot{
		routines: []Routine{{ID: "shower", Name: "Shower"}},
		steps: []Step{
			{ID: "s1", RoutineID: "shower", Order: 0, Seconds: 300},
			{ID: "s2", RoutineID: "shower", Order: 1, Seconds: 120},
		},
		runs: []Run{
			{ID: "done", RoutineID: "shower", Date: "2026-12-14", StartedAt: ms, FinishedAt: p64(ms + 425000)},
			{ID: "gone", RoutineID: "shower", Date: "2026-12-14", StartedAt: ms, FinishedAt: p64(ms + 1000), Abandoned: true},
		},
	}
	logs := logCards(sn, monday)
	if len(logs) != 1 {
		t.Fatalf("one finished run (abandoned left out): got %d cards", len(logs))
	}
	c := logs[0]
	if c.ID != "routine-run-done" || c.Lane != "log" || c.Title != "Shower · 2026-12-14" {
		t.Fatalf("log card: got id %q lane %q title %q", c.ID, c.Lane, c.Title)
	}
	if len(c.Items) != 2 || c.Items[0].Value != "7:00" || c.Items[1].Value != "7:05" {
		t.Fatalf("log items: want planned 7:00 and actual 7:05, got %+v", c.Items)
	}
}

// A workout started in Liftz runs as the phone's own routine "liftz": its run is a run, but no card names it.
func TestNoCardNamesTheRoutineOfLiftz(t *testing.T) {
	ms := monday.UnixMilli()
	first := "w"
	sn := snapshot{
		routines: []Routine{{ID: "liftz", Name: "Liftz"}},
		steps:    []Step{{ID: "w", RoutineID: "liftz", Seconds: 2700}},
		runs: []Run{
			{ID: "now", RoutineID: "liftz", StartedAt: ms - 48000, StepStartedAt: ms - 48000, CurrentStepID: &first},
			{ID: "done", RoutineID: "liftz", StartedAt: ms - 9e6, FinishedAt: p64(ms - 6e6), Date: "2026-12-14"},
		},
	}
	if cs := cardsAt(sn, monday); len(cs) != 1 || cs[0].ID != "routines-today" {
		t.Fatalf("want only Today, got %+v", cs)
	}
	if cur := currentAt(sn, ms); cur == nil || cur.RoutineID != "liftz" || len(sn.runs) != 2 {
		t.Fatalf("the run itself goes on: %+v, %d runs", cur, len(sn.runs))
	}
}
