// Package routines holds the routine data and rules defined in contract/routines/README.md.
// Every copy of a rule (here, and Kotlin in battle-center) passes contract/routines/cases.json.
package routines

import (
	"encoding/json"
	"math"
	"slices"
	"sort"
)

// Routine is one row of the routines table.
type Routine struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Color   string  `json:"color"`
	Mode    string  `json:"mode"`
	LeaveBy *string `json:"leaveBy"`
	TaskID  *string `json:"taskId"`
	Owner   string  `json:"owner"`
	Shared  bool    `json:"shared"`
	// UX3 options. Missing reads as the default: start "ask", tellOn phone, no skipCalendar.
	Start        string    `json:"start,omitempty"`
	TellOn       *[]TellTo `json:"tellOn,omitempty"`
	SkipCalendar *string   `json:"skipCalendar,omitempty"`
}

// Step is one row of the steps table. Seconds and MinSeconds are whole seconds.
type Step struct {
	ID         string           `json:"id"`
	RoutineID  string           `json:"routineId"`
	Order      int              `json:"order"`
	Name       string           `json:"name"`
	Emoji      string           `json:"emoji"`
	Seconds    int              `json:"seconds"`
	MinSeconds int              `json:"minSeconds"`
	Optional   bool             `json:"optional"`
	Note       string           `json:"note"`
	Actions    jsonList[Action] `json:"actions"`
	// UX3 step kinds. Missing kind is a timer.
	Kind   string   `json:"kind,omitempty"`
	Items  []string `json:"items,omitempty"`
	Breath *Breath  `json:"breath,omitempty"`
	Auto   bool     `json:"auto,omitempty"` // move on at zero (rule 2)
	Say    bool     `json:"say,omitempty"`  // the player reads the name aloud
	// Workout is "next" or a workout day's id (contract/workouts rule 1). Missing: no workout, unless the note says so.
	Workout string `json:"workout,omitempty"`
}

// Action is one entry of a step's actions. Args stays raw because the kind decides its shape.
type Action struct {
	Phase string          `json:"phase"`
	Kind  string          `json:"kind"`
	Args  json.RawMessage `json:"args"`
}

// Schedule is one row of the schedules table. Days use ISO weekdays, Monday = 1.
type Schedule struct {
	ID        string        `json:"id"`
	RoutineID string        `json:"routineId"`
	Time      string        `json:"time"`
	Days      jsonList[int] `json:"days"`
	Alarm     bool          `json:"alarm"`
}

// Run is one row of the runs table. Times are epoch milliseconds.
type Run struct {
	ID               string `json:"id"`
	RoutineID        string `json:"routineId"`
	Date             string `json:"date"`
	StartedAt        int64  `json:"startedAt"`
	FinishedAt       *int64 `json:"finishedAt"`
	Abandoned        bool   `json:"abandoned"`
	AvailableSeconds *int   `json:"availableSeconds"`
	LeaveByAt        *int64 `json:"leaveByAt"`
	// Lengths is the seconds of its Workout steps (contract/workouts rule 13), by step id. A step not in it lasts its own seconds.
	Lengths       map[string]int `json:"lengths,omitempty"`
	Device        string         `json:"device"`
	CurrentStepID *string        `json:"currentStepId"`
	StepStartedAt int64          `json:"stepStartedAt"`
	PausedAt      *int64         `json:"pausedAt"`
	PausedSeconds int            `json:"pausedSeconds"`
	ExtraSeconds  int            `json:"extraSeconds"`
	// LaterIDs are the steps put off with later, in the order they will be done (rule 7).
	LaterIDs jsonList[string] `json:"laterIds,omitempty"`
	// The rest is the hub's own; what a device writes in it is not taken.
	N         int               `json:"n,omitempty"`         // the run's number among those of its routine on its date; missing is 1
	House     map[string]string `json:"house,omitempty"`     // "stepId:phase:index": "done" or "failed", what came of a step's action
	Timers    []Timer           `json:"timers,omitempty"`    // the timers that its steps started
	PressedAt int64             `json:"pressedAt,omitempty"` // the last press that the hub applied
}

// StepRun is one row of the step_runs table.
type StepRun struct {
	ID             string `json:"id"`
	RunID          string `json:"runId"`
	StepID         string `json:"stepId"`
	PlannedSeconds int    `json:"plannedSeconds"`
	ExtraSeconds   int    `json:"extraSeconds"`
	ActualSeconds  int    `json:"actualSeconds"`
	Skipped        bool   `json:"skipped"`
	At             int64  `json:"at"`
}

// FittedStep is one step after Fit.
type FittedStep struct {
	ID      string `json:"id"`
	Seconds int    `json:"seconds"`
	Dropped bool   `json:"dropped"`
}

// FitResult is the output of Fit.
type FitResult struct {
	Steps        []FittedStep `json:"steps"`
	ShortSeconds int          `json:"shortSeconds"`
}

// Event is one thing that happens while a routine is played.
type Event struct {
	Type string `json:"type"`
	At   int64  `json:"at"`
}

// PlayResult is the state after Play.
type PlayResult struct {
	StepRuns      []StepRun `json:"stepRuns"`
	FinishedAt    *int64    `json:"finishedAt"`
	CurrentStepID *string   `json:"currentStepId"`
	LaterIDs      []string  `json:"laterIds,omitempty"`
}

// secondsBetween is whole seconds from one epoch-ms time to another, truncated toward zero.
func secondsBetween(from, to int64) int { return int((to - from) / 1000) }

func keptSum(steps []FittedStep) int {
	t := 0
	for _, s := range steps {
		if !s.Dropped {
			t += s.Seconds
		}
	}
	return t
}

// Fit is rule 1: drop optional steps from the last up, then trim toward each step's minimum in 15 s steps.
func Fit(steps []Step, available int) FitResult {
	out := make([]FittedStep, len(steps))
	for i, s := range steps {
		out[i] = FittedStep{ID: s.ID, Seconds: s.Seconds}
	}
	for i := len(steps) - 1; i >= 0 && keptSum(out) > available; i-- {
		if steps[i].Optional {
			out[i].Dropped = true
		}
	}
	m, f := 0, 0
	for i, s := range steps {
		if !out[i].Dropped {
			m += s.MinSeconds
			f += s.Seconds
		}
	}
	if keptSum(out) > available && f > m {
		ratio := math.Max(0, float64(available-m)/float64(f-m))
		for i, s := range steps {
			if !out[i].Dropped {
				out[i].Seconds = s.MinSeconds + int(math.Floor(math.Floor(float64(s.Seconds-s.MinSeconds)*ratio)/15))*15
			}
		}
	}
	return FitResult{Steps: out, ShortSeconds: max(0, keptSum(out)-available)}
}

// Remaining is rule 2: seconds left in the current step. Below zero is overtime.
func Remaining(planned, extra int, stepStartedAt int64, pausedSeconds int, pausedAt *int64, now int64) int {
	active := secondsBetween(stepStartedAt, now) - pausedSeconds
	if pausedAt != nil {
		active -= secondsBetween(*pausedAt, now)
	}
	return planned + extra - active
}

// Slack is rule 3: seconds ahead of the leave-by time. Positive is ahead.
func Slack(leaveByAt, now int64, remainingSeconds, restSeconds int) int {
	return secondsBetween(now, leaveByAt) - max(remainingSeconds, 0) - restSeconds
}

// ETA is rule 3: the estimated finish, epoch ms. Overtime adds nothing.
func ETA(now int64, remainingSeconds, restSeconds int) int64 {
	return now + int64(max(remainingSeconds, 0)+restSeconds)*1000
}

// Order is rule 7: the run's order, kept steps in step order with those in laterIDs moved to the end, in that order.
func Order(steps []Step, laterIDs []string) []Step {
	out := slices.Clone(steps)
	seen := map[string]bool{}
	for _, id := range laterIDs {
		i := indexOfStep(out, &id)
		if i < 0 || seen[id] {
			continue
		}
		seen[id] = true
		st := out[i]
		out = append(slices.Delete(out, i, i+1), st)
	}
	return out
}

// Play is rule 4: replays events over steps (in play order) from nothing started.
// Each StepRun id is "r:" + stepId, as the cases expect; the caller sets the real runId:stepId.
func Play(steps []Step, events []Event) PlayResult {
	res := PlayResult{StepRuns: []StepRun{}}
	cur := -1 // index of the current step; -1 before start and after the last step
	var started int64
	paused, extra := 0, 0
	var pausedAt *int64
	// active is rule 2's active seconds of the current step at time at.
	active := func(at int64) int {
		a := secondsBetween(started, at) - paused
		if pausedAt != nil {
			a -= secondsBetween(*pausedAt, at)
		}
		return a
	}
	closeStep := func(at int64, skipped bool) {
		s := steps[cur]
		res.StepRuns = append(res.StepRuns, StepRun{ID: "r:" + s.ID, StepID: s.ID, PlannedSeconds: s.Seconds,
			ExtraSeconds: extra, ActualSeconds: active(at), Skipped: skipped, At: at})
		cur++
		if cur >= len(steps) {
			res.FinishedAt = &at
			cur = -1
			return
		}
		started, paused, extra, pausedAt = at, 0, 0, nil
	}
	for _, e := range events {
		switch e.Type {
		case "start":
			if len(steps) > 0 {
				cur, started, paused, extra, pausedAt = 0, e.At, 0, 0, nil
			}
		case "add":
			if cur >= 0 {
				extra += 120
			}
		case "pause":
			if cur >= 0 {
				at := e.At
				pausedAt = &at
			}
		case "resume":
			if cur >= 0 && pausedAt != nil {
				paused += secondsBetween(*pausedAt, e.At)
				pausedAt = nil
			}
		case "done":
			if cur >= 0 {
				closeStep(e.At, false)
			}
		case "skip":
			if cur >= 0 {
				closeStep(e.At, true)
			}
		case "later":
			if cur >= 0 && cur < len(steps)-1 {
				id := steps[cur].ID
				res.LaterIDs = append(slices.DeleteFunc(res.LaterIDs, func(x string) bool { return x == id }), id)
				steps = Order(steps, []string{id}) // the next step is now at cur
				started, paused, extra, pausedAt = e.At, 0, 0, nil
			}
		}
	}
	if cur >= 0 {
		res.CurrentStepID = &steps[cur].ID
	}
	return res
}

// Learn is rule 5: a suggested step length from the last five runs not skipped, or nil.
func Learn(planned int, history []StepRun) *int {
	var a []int
	for _, h := range history {
		if !h.Skipped {
			a = append(a, h.ActualSeconds)
		}
		if len(a) == 5 {
			break
		}
	}
	if len(a) < 3 {
		return nil
	}
	sort.Ints(a)
	n := len(a)
	med := a[(n-1)/2]
	if n%2 == 0 {
		med = (a[n/2-1] + a[n/2]) / 2
	}
	s := (2*med + 30) / 60 * 30 // nearest 30 s, a half rounds up
	diff := max(s-planned, planned-s)
	if diff >= 60 && 5*diff >= planned {
		return &s
	}
	return nil
}

// Stale is rule 6: an action received more than two minutes after it was issued never runs.
func Stale(issuedAt, receivedAt int64) bool { return receivedAt-issuedAt > 120000 }

// jsonList reads a JSON array, or the same array sent as JSON text (Battle Center before RL6 did that).
type jsonList[T any] []T

func (l *jsonList[T]) UnmarshalJSON(b []byte) error {
	var text string
	if json.Unmarshal(b, &text) == nil {
		b = []byte(text)
	}
	if len(b) == 0 { // JSON null, or an empty text
		*l = nil
		return nil
	}
	return json.Unmarshal(b, (*[]T)(l))
}
