package workouts

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
	"github.com/tudy/tuditek-hub/modules/routines"
)

func setID(s Set) string { return fmt.Sprintf("%s:%s:%d", s.WorkoutID, s.ExerciseID, s.Number) }

func init() {
	for table := range tables {
		sync.Check(table, func(data json.RawMessage) error {
			if p := Valid(table, data); p != "" {
				return errors.New(p)
			}
			return nil
		})
	}
	sync.Before(before)
}

// before refuses a row whose own id is not its change's, and gives a Workout step back the day an older app dropped:
// it wrote the row without the field, but the kind word in the note says it is still a workout.
func before(s *store.Store, batch []store.Change) ([]store.Change, error) {
	var held map[string]string // step id: its workout field
	for i, c := range batch {
		if c.Deleted {
			continue
		}
		if tables[c.Table] != nil {
			var row struct{ ID string }
			if json.Unmarshal(c.Data, &row) == nil && row.ID != c.ID {
				return nil, fmt.Errorf("%s %s: id", c.Table, c.ID)
			}
		}
		if c.Table != "steps" {
			continue
		}
		var row map[string]json.RawMessage
		var step struct{ Note, Workout string }
		if json.Unmarshal(c.Data, &row) != nil || json.Unmarshal(c.Data, &step) != nil {
			continue // the routines' own check refuses it
		}
		if held == nil {
			was, err := s.Latest("steps")
			if err != nil {
				return nil, err
			}
			held = map[string]string{}
			for _, h := range was {
				var old struct{ Workout string }
				if !h.Deleted && json.Unmarshal(h.Data, &old) == nil {
					held[h.ID] = old.Workout
				}
			}
		}
		if _, sent := row["workout"]; !sent && hasKindWord(step.Note) && held[c.ID] != "" {
			step.Workout = held[c.ID]
			row["workout"], _ = json.Marshal(step.Workout)
			data, err := json.Marshal(row)
			if err != nil {
				return nil, err
			}
			batch[i].Data = data
		}
		held[c.ID] = step.Workout
	}
	return batch, nil
}

// load returns a table's rows. A deleted row is given to gone, which says whether to keep what is left of it.
func load[T any](s *store.Store, table string, gone func(id string, v *T) bool) ([]T, error) {
	cs, err := s.Latest(table)
	if err != nil {
		return nil, err
	}
	out := []T{}
	for _, c := range cs {
		var v T
		if err := json.Unmarshal(c.Data, &v); err != nil && !c.Deleted {
			return nil, fmt.Errorf("%s %s: %w", table, c.ID, err)
		}
		if !c.Deleted || gone(c.ID, &v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// Answer is GET /v1/workouts/run/{runId}: a run's workout, running or still to come.
type Answer struct {
	RunID      string         `json:"runId"`
	StepID     string         `json:"stepId"`
	WorkoutID  string         `json:"workoutId"`
	Running    bool           `json:"running"`
	Day        *Named         `json:"day"`
	StartedAt  *int64         `json:"startedAt"`
	FinishedAt *int64         `json:"finishedAt"`
	Exercises  []ShowExercise `json:"exercises"`
	Next       *NextSet       `json:"next"`
	Rest       *Rest          `json:"rest"`
}

type Named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ShowExercise is one exercise of an Answer, beside its last time and its best before this workout.
type ShowExercise struct {
	Named
	Note        string    `json:"note"`
	RestSeconds int       `json:"restSeconds"`
	WeightStep  float64   `json:"weightStep"`
	Sets        int       `json:"sets"`
	Skipped     bool      `json:"skipped"`
	Last        *LastTime `json:"last"`
	Best        *Load     `json:"best"`
	Today       []DoneSet `json:"today"`
	Beaten      bool      `json:"beaten"`
}

// LastTime is when an exercise was last done, and its sets then.
type LastTime struct {
	At   int64     `json:"at"`
	Sets []DoneSet `json:"sets"`
}

// DoneSet is one set done. At is left out for last time's.
type DoneSet struct {
	Number int `json:"number"`
	Load
	At int64 `json:"at,omitempty"`
}

// NextSet is the set that is up and what it starts at.
type NextSet struct {
	Place
	Load
}

func done(sets []Set, at bool) []DoneSet {
	out := []DoneSet{}
	for _, s := range sets {
		d := DoneSet{Number: s.Number, Load: Load{s.Weight, s.Reps}}
		if at {
			d.At = s.At
		}
		out = append(out, d)
	}
	return out
}

// ForRun answers for a run at now: its first Workout step that is running or still to come, or nil. False: there is no such run.
// shortcut: every set ever done is read on each call (6,000 in two years), upgrade: keep last and best per exercise.
func ForRun(s *store.Store, runID string, now int64) (*Answer, bool, error) {
	steps, running, ok, err := routines.StepsLeft(s, runID)
	if err != nil || !ok {
		return nil, ok, err
	}
	at := slices.IndexFunc(steps, func(st routines.Step) bool { return WorkoutOf(st.Workout, st.Note) != "" })
	if at < 0 {
		return nil, true, nil
	}
	step := steps[at]
	a := &Answer{RunID: runID, StepID: step.ID, WorkoutID: runID + ":" + step.ID, Running: step.ID == running, Exercises: []ShowExercise{}}

	// A day or exercise deleted outright counts as removed: what was done with it stays.
	days, err := load(s, "workout_days", func(id string, d *Day) bool { d.ID, d.Removed = id, true; return true })
	if err != nil {
		return nil, true, err
	}
	known, err := load(s, "exercises", func(id string, e *Exercise) bool { e.ID, e.Removed = id, true; return true })
	if err != nil {
		return nil, true, err
	}
	deleted := map[string]bool{}
	workouts, err := load(s, "workouts", func(id string, _ *Workout) bool { deleted[id] = true; return false })
	if err != nil {
		return nil, true, err
	}
	sets, err := load(s, "sets", func(string, *Set) bool { return false })
	if err != nil {
		return nil, true, err
	}
	sets = filter(sets, func(x Set) bool { return !deleted[x.WorkoutID] })
	exercises := map[string]Exercise{}
	for _, e := range known {
		exercises[e.ID] = e
	}
	dayOf := func(id string) *Day {
		if i := slices.IndexFunc(days, func(d Day) bool { return d.ID == id }); i >= 0 {
			return &days[i]
		}
		return nil
	}

	var day *Day
	var entries []Entry
	before := now
	if i := slices.IndexFunc(workouts, func(w Workout) bool { return w.ID == a.WorkoutID }); i >= 0 {
		w := workouts[i]
		a.StartedAt, a.FinishedAt, entries, before = &w.StartedAt, w.FinishedAt, w.Exercises, w.StartedAt
		if w.DayID != nil {
			day = dayOf(*w.DayID)
		}
	} else if day = dayOf(DayFor(WorkoutOf(step.Workout, step.Note), days, workouts)); day != nil {
		entries = filter(day.Exercises, func(e Entry) bool { return !exercises[e.ExerciseID].Removed })
	}
	if day != nil {
		a.Day = &Named{day.ID, day.Name}
	}

	own := filter(sets, func(x Set) bool { return x.WorkoutID == a.WorkoutID })
	entries = Today(entries, own)
	next := UpNext(entries, own)
	for _, e := range entries {
		x := exercises[e.ExerciseID]
		today := filter(own, func(x Set) bool { return x.ExerciseID == e.ExerciseID })
		slices.SortFunc(today, byNumber)
		show := ShowExercise{Named: Named{e.ExerciseID, x.Name}, Note: x.Note, RestSeconds: x.RestSeconds, WeightStep: x.WeightStep,
			Sets: e.Sets, Skipped: e.Skipped, Today: done(today, true)}
		var last, earlier []Set
		for i, p := range History(e.ExerciseID, sets, a.WorkoutID, before) {
			if i == 0 {
				last, show.Last = p.Sets, &LastTime{p.At, done(p.Sets, false)}
			}
			earlier = append(earlier, p.Sets...)
		}
		show.Best, show.Beaten = Best(earlier), Beaten(today, last)
		if next != nil && next.ExerciseID == e.ExerciseID {
			a.Next = &NextSet{*next, Start(next.Number, today, last)}
		}
		a.Exercises = append(a.Exercises, show)
	}
	if a.FinishedAt == nil {
		a.Rest = RestNow(own, now)
	}
	return a, true, nil
}

// Routes serves GET /v1/workouts/run/{runId} behind the hub's door.
func Routes(mux *http.ServeMux, s *store.Store) {
	mux.HandleFunc("GET /v1/workouts/run/{runId}", func(w http.ResponseWriter, r *http.Request) {
		a, ok, err := ForRun(s, r.PathValue("runId"), time.Now().UnixMilli())
		switch {
		case err != nil:
			http.Error(w, err.Error(), 500)
		case !ok:
			http.Error(w, "no such run", 404)
		default:
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(a)
		}
	})
}
