package workouts

import (
	"cmp"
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
	sync.Before(keep)
	routines.Lengths = lengths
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

// added is the fields that a row has only since version 2. An older app that writes the row leaves them out.
var added = map[string][]string{
	"workout_days": {"v", "minutes", "shortMinutes", "when", "home"},
	"exercises":    {"v", "count", "load", "unit", "sides", "muscles", "helps", "lib", "places"},
	"workouts":     {"v", "place", "short"},
	"sets":         {"v", "kind", "left"},
	"runs":         {"lengths"},
}

type fields = map[string]json.RawMessage

func fieldsOf(c store.Change) fields {
	var f fields
	if c.Deleted || json.Unmarshal(c.Data, &f) != nil {
		return nil
	}
	return f
}

// putBack gives row what an older app left out of it, from was. It says whether it changed anything.
func putBack(table string, row, was fields) bool {
	changed := copyMissing(row, was, added[table]...)
	var now, old []fields
	if json.Unmarshal(row["exercises"], &now) != nil || json.Unmarshal(was["exercises"], &old) != nil {
		return changed
	}
	id := func(es []fields, i int) string { // the exercise at a place, "" past the end
		var id string
		if i < len(es) {
			json.Unmarshal(es[i]["exerciseId"], &id)
		}
		return id
	}
	entries := false
	for i, e := range now {
		at := -1
		for j := range old {
			if id(old, j) == id(now, i) {
				at = j
			}
		}
		if e == nil || at < 0 {
			continue
		}
		entries = copyMissing(e, old[at], "plan", "move") || entries
		if id(now, i+1) == id(old, at+1) { // a pair stays one only while the same two are next to each other
			entries = copyMissing(e, old[at], "pair") || entries
		}
	}
	if entries {
		row["exercises"], _ = json.Marshal(now)
	}
	return changed || entries
}

func copyMissing(to, from fields, names ...string) bool {
	changed := false
	for _, n := range names {
		if _, sent := to[n]; !sent && from[n] != nil {
			to[n], changed = from[n], true
		}
	}
	return changed
}

// keep makes sure that an app older than version 2 never loses what it doesn't know: the hub puts it back into the row.
// It also gives a run started without lengths the lengths of its Workout steps (rule 13).
// shortcut: a set edited again reads all sets, upgrade: a store call for one row when that is slow.
func keep(s *store.Store, batch []store.Change) ([]store.Change, error) {
	held := map[string]map[string]store.Change{} // table: id: the newest change, in the store or earlier in this batch
	loaded := map[string]bool{}
	holding := func(c store.Change) (store.Change, bool, error) {
		if held[c.Table] == nil {
			held[c.Table] = map[string]store.Change{}
		}
		if !loaded[c.Table] {
			if seen, err := s.Seen(c.Table, c.ID, 0); err != nil {
				return c, false, err
			} else if seen {
				rows, err := s.Latest(c.Table)
				if err != nil {
					return c, false, err
				}
				for _, r := range rows {
					if h, ok := held[c.Table][r.ID]; !ok || newer(r, h) {
						held[c.Table][r.ID] = r
					}
				}
				loaded[c.Table] = true
			}
		}
		h, ok := held[c.Table][c.ID]
		return h, ok, nil
	}
	out := []store.Change{}
	for _, c := range batch {
		row := fieldsOf(c)
		if added[c.Table] == nil {
			out = append(out, c)
			continue
		}
		h, was, err := holding(c)
		if err != nil {
			return nil, err
		}
		late := was && newer(h, c) // it comes after a newer row, which stays the one that counts
		if row != nil {
			old := fieldsOf(h)
			changed := false
			switch {
			case c.Table == "runs":
				if was {
					changed = putBack(c.Table, row, old)
				} else if row["lengths"] == nil {
					if changed, err = startLengths(s, row); err != nil {
						return nil, err
					}
				}
			case row["v"] == nil && old["v"] != nil && !late:
				changed = putBack(c.Table, row, old)
			case row["v"] != nil && old != nil && old["v"] == nil && late && putBack(c.Table, old, row):
				out = append(out, c)
				c, row, changed, late = h, old, true, false // the newer row again, one moment later, with what it left out
				c.UpdatedAt++
			}
			if changed {
				if c.Data, err = json.Marshal(row); err != nil {
					return nil, err
				}
			}
		}
		if !late {
			held[c.Table][c.ID] = c
		}
		out = append(out, c)
	}
	return out, nil
}

func newer(a, b store.Change) bool {
	return cmp.Or(cmp.Compare(a.UpdatedAt, b.UpdatedAt), cmp.Compare(a.DeviceID, b.DeviceID)) > 0
}

// startLengths fills in the lengths of a run that has just started. It says whether there were any.
func startLengths(s *store.Store, row fields) (bool, error) {
	data, err := json.Marshal(row)
	if err != nil {
		return false, err
	}
	var run routines.Run
	if json.Unmarshal(data, &run) != nil || run.FinishedAt != nil || run.Abandoned {
		return false, nil
	}
	steps, err := load(s, "steps", func(string, *routines.Step) bool { return false })
	if err != nil {
		return false, err
	}
	ls, err := lengths(s, filter(steps, func(st routines.Step) bool { return st.RoutineID == run.RoutineID }), run.Date, run.StartedAt)
	if err != nil || len(ls) == 0 {
		return false, err
	}
	row["lengths"], err = json.Marshal(ls)
	return true, err
}

// lengths is rule 13 for a run that starts at now: the seconds of each Workout step whose day says how long it is.
func lengths(s *store.Store, steps []routines.Step, date string, now int64) (map[string]int, error) {
	steps = filter(steps, func(st routines.Step) bool { return WorkoutOf(st.Workout, st.Note) != "" })
	if len(steps) == 0 {
		return nil, nil
	}
	b, err := readBook(s)
	if err != nil {
		return nil, err
	}
	b.workouts = filter(b.workouts, func(w Workout) bool { return w.FinishedAt == nil || *w.FinishedAt <= now }) // a run may arrive late
	out := map[string]int{}
	for _, st := range steps {
		if day := b.day(b.dayFor(st, On{date, now})); day != nil && day.Minutes != nil {
			out[st.ID] = LengthOf(day, false, st.Seconds)
		}
	}
	return out, nil
}

// book is the rows that say which day a step opens.
type book struct {
	days     []Day
	workouts []Workout
	plans    []Plan
	deleted  map[string]bool // workouts deleted outright
}

func readBook(s *store.Store) (b book, err error) {
	// A day deleted outright counts as removed: what was done with it stays.
	if b.days, err = load(s, "workout_days", func(id string, d *Day) bool { d.ID, d.Removed = id, true; return true }); err != nil {
		return b, err
	}
	if b.plans, err = load(s, "workout_plans", func(string, *Plan) bool { return false }); err != nil {
		return b, err
	}
	b.deleted = map[string]bool{}
	b.workouts, err = load(s, "workouts", func(id string, _ *Workout) bool { b.deleted[id] = true; return false })
	return b, err
}

func (b book) day(id string) *Day {
	if i := slices.IndexFunc(b.days, func(d Day) bool { return d.ID == id }); i >= 0 {
		return &b.days[i]
	}
	return nil
}

func (b book) dayFor(st routines.Step, on On) string {
	return DayFor(WorkoutOf(st.Workout, st.Note), b.days, b.workouts, b.plans, on)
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
	Place      string         `json:"place,omitempty"` // the day's version, once it is started: "gym" or "home"
	Short      bool           `json:"short,omitempty"`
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
	// Left out when the setup doesn't say them.
	Plan  []Planned `json:"plan,omitempty"`
	Move  *int      `json:"move,omitempty"`
	Pair  bool      `json:"pair,omitempty"`
	Count string    `json:"count,omitempty"`
	Load  string    `json:"load,omitempty"`
	Unit  string    `json:"unit,omitempty"`
	Sides bool      `json:"sides,omitempty"`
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
	At   int64  `json:"at,omitempty"`
	Kind string `json:"kind,omitempty"` // left out for a work set
	Left *int   `json:"left,omitempty"`
}

// NextSet is the set that is up and what it starts at.
type NextSet struct {
	Place
	Load
	Kind string `json:"kind,omitempty"` // left out for a work set
}

// special is a set's kind, "" for a work set.
func special(kind string) string {
	if kind == "work" {
		return ""
	}
	return kind
}

func done(sets []Set, at bool) []DoneSet {
	out := []DoneSet{}
	for _, s := range sets {
		d := DoneSet{Number: s.Number, Load: Load{s.Weight, s.Reps}, Kind: special(s.Kind), Left: s.Left}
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
	steps, running, run, err := routines.StepsLeft(s, runID)
	if err != nil || run == nil {
		return nil, false, err
	}
	at := slices.IndexFunc(steps, func(st routines.Step) bool { return WorkoutOf(st.Workout, st.Note) != "" })
	if at < 0 {
		return nil, true, nil
	}
	step := steps[at]
	a := &Answer{RunID: runID, StepID: step.ID, WorkoutID: runID + ":" + step.ID, Running: step.ID == running, Exercises: []ShowExercise{}}

	b, err := readBook(s)
	if err != nil {
		return nil, true, err
	}
	known, err := load(s, "exercises", func(id string, e *Exercise) bool { e.ID, e.Removed = id, true; return true })
	if err != nil {
		return nil, true, err
	}
	sets, err := load(s, "sets", func(string, *Set) bool { return false })
	if err != nil {
		return nil, true, err
	}
	sets = filter(sets, func(x Set) bool { return !b.deleted[x.WorkoutID] })
	exercises := map[string]Exercise{}
	for _, e := range known {
		exercises[e.ID] = e
	}

	var day *Day
	var entries []Entry
	before := now
	if i := slices.IndexFunc(b.workouts, func(w Workout) bool { return w.ID == a.WorkoutID }); i >= 0 {
		w := b.workouts[i]
		a.Place, a.Short = w.Place, w.Short
		a.StartedAt, a.FinishedAt, entries, before = &w.StartedAt, w.FinishedAt, w.Exercises, w.StartedAt
		if w.DayID != nil {
			day = b.day(*w.DayID)
		}
	} else if day = b.day(b.dayFor(step, On{run.Date, now})); day != nil {
		entries = DayList(*day, "", false, func(id string) bool { return exercises[id].Removed })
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
			Sets: e.Sets, Skipped: e.Skipped, Today: done(today, true),
			Plan: e.Plan, Move: e.Move, Pair: e.Pair, Count: x.Count, Load: x.Load, Unit: x.Unit, Sides: x.Sides}
		var last, earlier []Set
		for i, p := range History(e.ExerciseID, sets, a.WorkoutID, before) {
			if i == 0 {
				last, show.Last = p.Sets, &LastTime{p.At, done(p.Sets, false)}
			}
			earlier = append(earlier, p.Sets...)
		}
		show.Best, show.Beaten = Best(earlier, x.Load), Beaten(today, last, x.Load)
		if next != nil && next.ExerciseID == e.ExerciseID {
			a.Next = &NextSet{Place: *next, Load: Start(next.Number, today, last, e)}
			if p := e.planned(next.Number); p != nil {
				a.Next.Kind = special(p.Kind)
			}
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
