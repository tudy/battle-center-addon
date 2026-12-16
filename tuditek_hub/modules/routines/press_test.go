package routines

import (
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
)

// press sends one press from the test phone and fails the test on an error.
func press(t *testing.T, s *store.Store, kind, stepID string, at int64) string {
	t.Helper()
	got, err := Press(s, "phone", kind, stepID, at)
	if err != nil {
		t.Fatalf("press %s: %v", kind, err)
	}
	return got
}

// twoStepRoutine writes a routine with a task (t1) and two 60 s and 120 s steps, and a run started at 0 on step one.
func twoStepRoutine(t *testing.T, s *store.Store) {
	put(t, s, "routines", "r1", map[string]any{"id": "r1", "name": "Two", "color": "accent", "mode": "timed", "owner": "tudy", "taskId": "t1"})
	put(t, s, "steps", "s1", map[string]any{"id": "s1", "routineId": "r1", "order": 0, "name": "One", "seconds": 60, "minSeconds": 60})
	put(t, s, "steps", "s2", map[string]any{"id": "s2", "routineId": "r1", "order": 1, "name": "Two", "seconds": 120, "minSeconds": 120})
	put(t, s, "runs", "run1", map[string]any{"id": "run1", "routineId": "r1", "startedAt": 0, "stepStartedAt": 0, "currentStepId": "s1", "device": "phone"})
}

// TestPressMatchesPlay: add, pause, resume, done, done on a 2-step routine leaves the store as play() says,
// and the finished run ticks its task once.
func TestPressMatchesPlay(t *testing.T) {
	s, _ := setup(t)
	twoStepRoutine(t, s)
	presses := []struct {
		kind, stepID string
		at           int64
	}{{"add", "s1", 10000}, {"pause", "s1", 30000}, {"resume", "s1", 40000}, {"done", "s1", 100000}, {"done", "s2", 150000}}
	for _, p := range presses {
		if got := press(t, s, p.kind, p.stepID, p.at); got != "ok" {
			t.Fatalf("%s at %d: got %q, want ok", p.kind, p.at, got)
		}
	}

	steps := []Step{{ID: "s1", Seconds: 60, MinSeconds: 60}, {ID: "s2", Seconds: 120, MinSeconds: 120}}
	want := Play(steps, []Event{{"start", 0}, {"add", 10000}, {"pause", 30000}, {"resume", 40000}, {"done", 100000}, {"done", 150000}})
	stepRuns := map[string]StepRun{}
	for _, sr := range rowsOf[StepRun](t, s, "step_runs") {
		stepRuns[sr.ID] = sr
	}
	for _, w := range want.StepRuns {
		got, ok := stepRuns["run1:"+w.StepID]
		if !ok || got.PlannedSeconds != w.PlannedSeconds || got.ExtraSeconds != w.ExtraSeconds ||
			got.ActualSeconds != w.ActualSeconds || got.Skipped != w.Skipped || got.At != w.At {
			t.Errorf("step run %s: got %+v, want play's %+v", w.StepID, got, w)
		}
	}
	runs := rowsOf[Run](t, s, "runs")
	if len(runs) != 1 || runs[0].FinishedAt == nil || *runs[0].FinishedAt != 150000 || runs[0].CurrentStepID != nil {
		t.Errorf("run after finish: got %+v, want finishedAt 150000 and no current step", runs)
	}
	ticks := 0
	for _, c := range rowsOf[tick](t, s, "completions") {
		if c.TaskID == "t1" {
			ticks++
		}
	}
	if ticks != 1 {
		t.Errorf("task ticks: got %d, want 1", ticks)
	}
}

// TestPressNoRunAndEnded: no current run returns none; a press with no current step returns ended and writes nothing.
func TestPressNoRunAndEnded(t *testing.T) {
	s, _ := setup(t)
	if got := press(t, s, "add", "s1", 10000); got != "none" {
		t.Errorf("no run: got %q, want none", got)
	}
	put(t, s, "routines", "r1", map[string]any{"id": "r1", "name": "Two", "color": "accent", "mode": "timed", "owner": "tudy"})
	put(t, s, "steps", "s1", map[string]any{"id": "s1", "routineId": "r1", "order": 0, "name": "One", "seconds": 60, "minSeconds": 60})
	put(t, s, "runs", "run1", map[string]any{"id": "run1", "routineId": "r1", "startedAt": 0, "stepStartedAt": 0, "device": "phone"})
	if got := press(t, s, "done", "s1", 10000); got != "ended" {
		t.Errorf("no current step: got %q, want ended", got)
	}
	if n := len(rowsOf[StepRun](t, s, "step_runs")); n != 0 {
		t.Errorf("step_runs written after ended: %d", n)
	}
}

// rowsOf is the live rows of a table, failing the test on a read error.
func rowsOf[T any](t *testing.T, s *store.Store, tbl string) []T {
	t.Helper()
	v, err := load[T](s, tbl)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestPressStaleStepChangesNothing: after the phone has moved on to step two, a late done for step one returns
// ended and the store is unchanged.
func TestPressStaleStepChangesNothing(t *testing.T) {
	s, _ := setup(t)
	twoStepRoutine(t, s)
	press(t, s, "done", "s1", 100000)
	stepRunsBefore := len(rowsOf[StepRun](t, s, "step_runs"))
	runsBefore := rowsOf[Run](t, s, "runs")
	if got := press(t, s, "done", "s1", 110000); got != "ended" {
		t.Fatalf("late done for s1: got %q, want ended", got)
	}
	runsAfter := rowsOf[Run](t, s, "runs")
	if n := len(rowsOf[StepRun](t, s, "step_runs")); n != stepRunsBefore {
		t.Errorf("step_runs changed after ended: %d, want %d", n, stepRunsBefore)
	}
	if len(runsAfter) != 1 || len(runsBefore) != 1 || runsAfter[0].CurrentStepID == nil || *runsAfter[0].CurrentStepID != "s2" ||
		runsAfter[0].FinishedAt != nil || runsAfter[0].StepStartedAt != runsBefore[0].StepStartedAt {
		t.Errorf("run changed after ended: got %+v, want still on s2", runsAfter)
	}
}

// TestPressStartRefused: no press starts a run; start is an unknown press and writes nothing.
func TestPressStartRefused(t *testing.T) {
	s, _ := setup(t)
	twoStepRoutine(t, s)
	if _, err := Press(s, "phone", "start", "s1", 10000); err == nil {
		t.Fatal("start: want an unknown press error")
	}
	if n := len(rowsOf[StepRun](t, s, "step_runs")); n != 0 {
		t.Errorf("step_runs written by refused start: %d", n)
	}
}
