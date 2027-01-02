package routines

import (
	"slices"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
)

// showDoneMs is how long a finished run stays on a display: long enough for "Time to go".
const showDoneMs = 3 * 60 * 1000

// Showing is a run as a display draws it (contract/tv). Times are epoch milliseconds, so the display counts by itself.
type Showing struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Steps         []ShowStep `json:"steps"` // the run's order (rule 7), with its planned seconds
	At            int        `json:"at"`    // the running step's place in Steps
	StepStartedAt int64      `json:"stepStartedAt"`
	PausedAt      *int64     `json:"pausedAt"`
	PausedSeconds int        `json:"pausedSeconds"`
	ExtraSeconds  int        `json:"extraSeconds"`
	LeaveByAt     *int64     `json:"leaveByAt"`
	GoalAt        int64      `json:"goalAt"` // ahead and behind are counted from here
	FinishedAt    *int64     `json:"finishedAt"`
}

// ShowStep is one step of a Showing.
type ShowStep struct {
	Name    string `json:"name"`
	Emoji   string `json:"emoji"`
	Seconds int    `json:"seconds"`
}

// Show is the run a display shows now, or nil: the current one, or the newest one for a short while after it finished.
func Show(s *store.Store, now time.Time) (*Showing, error) {
	sn, err := read(s)
	if err != nil {
		return nil, err
	}
	ms := now.UnixMilli()
	run := currentRun(sn, ms)
	for i := range sn.runs {
		r := &sn.runs[i]
		if _, ok := sn.routine(r.RoutineID); ok && !r.Abandoned && r.FinishedAt != nil && ms-*r.FinishedAt < showDoneMs && (run == nil || r.StartedAt > run.StartedAt) {
			run = r
		}
	}
	if run == nil {
		return nil, nil
	}
	kept := keptPlan(sn, run)
	at := indexOfStep(kept, run.CurrentStepID)
	if len(kept) == 0 || at < 0 && run.FinishedAt == nil {
		return nil, nil // its steps were deleted, or have not arrived yet
	}
	if at < 0 {
		at = len(kept) - 1
	}
	rt, _ := sn.routine(run.RoutineID)
	if rt.ID == liftz {
		rt.Name = kept[0].Name // "Workout"
	}
	out := &Showing{ID: run.ID, Name: rt.Name, Steps: []ShowStep{}, At: at, StepStartedAt: run.StepStartedAt, PausedAt: run.PausedAt,
		PausedSeconds: run.PausedSeconds, ExtraSeconds: run.ExtraSeconds, LeaveByAt: run.LeaveByAt, FinishedAt: run.FinishedAt}
	seconds := run.ExtraSeconds
	for _, st := range kept {
		out.Steps = append(out.Steps, ShowStep{Name: st.Name, Emoji: st.Emoji, Seconds: st.Seconds})
		seconds += st.Seconds
	}
	if run.LeaveByAt != nil {
		out.GoalAt = *run.LeaveByAt
		return out, nil
	}
	// With no leave-by time the goal is the plan as it was at the start, plus every "+2": minutes asked for are not lateness.
	past, err := load[StepRun](s, "step_runs")
	if err != nil {
		return nil, err
	}
	for _, p := range past {
		if p.RunID == run.ID {
			seconds += p.ExtraSeconds
		}
	}
	out.GoalAt = run.StartedAt + int64(seconds)*1000
	return out, nil
}

// StepsLeft is a run's steps that are not over, in the run's order, and the id of the running one. A run that is over has none.
// run is nil when there is no such run.
func StepsLeft(s *store.Store, runID string) (left []Step, running string, run *Run, err error) {
	sn, err := read(s)
	if err != nil {
		return nil, "", nil, err
	}
	i := slices.IndexFunc(sn.runs, func(r Run) bool { return r.ID == runID })
	if i < 0 {
		return nil, "", nil, nil
	}
	run = &sn.runs[i]
	kept := keptPlan(sn, run)
	at := indexOfStep(kept, run.CurrentStepID)
	if run.FinishedAt != nil || run.Abandoned || at < 0 {
		return nil, "", run, nil
	}
	past, err := load[StepRun](s, "step_runs")
	if err != nil {
		return nil, "", nil, err
	}
	over := map[string]bool{} // a step still to come can be skipped ahead of its turn (rule 4)
	for _, p := range past {
		if p.RunID == runID {
			over[p.StepID] = true
		}
	}
	for j, st := range kept[at:] {
		if j == 0 || !over[st.ID] {
			left = append(left, st)
		}
	}
	return left, kept[at].ID, run, nil
}

// TaskIDs is the habits that routines tick when they finish.
func TaskIDs(s *store.Store) (map[string]bool, error) {
	rs, err := load[Routine](s, "routines")
	out := map[string]bool{}
	for _, r := range rs {
		if r.TaskID != nil {
			out[*r.TaskID] = true
		}
	}
	return out, err
}
