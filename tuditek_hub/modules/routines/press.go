package routines

import (
	"encoding/json"
	"fmt"

	"github.com/tudy/tuditek-hub/core/store"
)

// tick is the data of a completions row, the same shape the tasks module reads.
type tick struct {
	TaskID string `json:"taskId"`
	At     int64  `json:"at"`
}

// Press applies one press (add, pause, resume, done or skip) for step stepID from device at time at to the current run.
// It returns "none" with no current run, "ended" when stepID is not the run's current step (the phone moved on, so
// the press changes nothing), else "ok". No press starts a run: start is refused as an unknown press.
// Everything it changes is written as sync changes from device: the runs row, the step_runs that closed, and on
// a finished run the routine's task tick (completions id runId:routine, once).
func Press(s *store.Store, device, kind, stepID string, at int64) (string, error) {
	switch kind {
	case "add", "pause", "resume", "done", "skip":
	default:
		return "", fmt.Errorf("unknown press %q", kind)
	}
	sn, err := read(s)
	if err != nil {
		return "", err
	}
	run := currentRun(sn, at)
	if run == nil {
		return "none", nil
	}
	if run.CurrentStepID == nil || *run.CurrentStepID != stepID {
		return "ended", nil
	}
	kept := keptPlan(sn, run)
	from := indexOfStep(kept, run.CurrentStepID)
	if from < 0 || from >= len(kept) {
		return "ended", nil
	}

	// Rebuild the current step's clock as play() events, so play() applies the press to it.
	events := []Event{{Type: "start", At: run.StepStartedAt}}
	for i := 0; i < run.ExtraSeconds/120; i++ {
		events = append(events, Event{Type: "add", At: run.StepStartedAt})
	}
	if run.PausedSeconds > 0 {
		events = append(events,
			Event{Type: "pause", At: run.StepStartedAt},
			Event{Type: "resume", At: run.StepStartedAt + int64(run.PausedSeconds)*1000})
	}
	if run.PausedAt != nil {
		events = append(events, Event{Type: "pause", At: *run.PausedAt})
	}
	events = append(events, Event{Type: kind, At: at})
	// The steps from the current one on, so play() index 0 is the current step.
	res, clock := play(kept[from:], events)

	var cs []store.Change
	for _, sr := range res.StepRuns {
		sr.ID = run.ID + ":" + sr.StepID
		sr.RunID = run.ID
		b, err := json.Marshal(sr)
		if err != nil {
			return "", err
		}
		cs = append(cs, store.Change{Table: "step_runs", ID: sr.ID, UpdatedAt: sr.At, DeviceID: device, Data: b})
	}

	nr := *run
	nr.CurrentStepID = res.CurrentStepID
	nr.StepStartedAt = clock.stepStartedAt
	nr.PausedAt = clock.pausedAt
	nr.PausedSeconds = clock.paused
	nr.ExtraSeconds = clock.extra
	nr.FinishedAt = res.FinishedAt
	if res.FinishedAt != nil {
		nr.PausedAt, nr.PausedSeconds, nr.ExtraSeconds = nil, 0, 0
		if rt, _ := sn.routine(run.RoutineID); rt.TaskID != nil {
			b, err := json.Marshal(tick{TaskID: *rt.TaskID, At: at})
			if err != nil {
				return "", err
			}
			cs = append(cs, store.Change{Table: "completions", ID: run.ID + ":" + rt.ID, UpdatedAt: at, DeviceID: device, Data: b})
		}
	}
	b, err := json.Marshal(nr)
	if err != nil {
		return "", err
	}
	cs = append(cs, store.Change{Table: "runs", ID: nr.ID, UpdatedAt: at, DeviceID: device, Data: b})
	if _, err := s.Add(cs); err != nil {
		return "", err
	}
	return "ok", nil
}
