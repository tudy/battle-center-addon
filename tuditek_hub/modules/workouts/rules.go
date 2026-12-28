// Package workouts holds the workout data and rules defined in contract/workouts/README.md.
// Every copy of a rule (here, Kotlin in battle-center, Monkey C on the watch) passes contract/workouts/cases.json.
package workouts

import (
	"cmp"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tudy/tuditek-hub/core/store"
)

// Day is one row of the workout_days table.
type Day struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Order     int     `json:"order"`
	Exercises []Entry `json:"exercises"`
	Removed   bool    `json:"removed"`
}

// Entry is one exercise in a day's or a workout's list. Skipped is only a workout's.
type Entry struct {
	ExerciseID string `json:"exerciseId"`
	Sets       int    `json:"sets"`
	Skipped    bool   `json:"skipped"`
}

// Exercise is one row of the exercises table. Weights are in lb.
type Exercise struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	RestSeconds int     `json:"restSeconds"`
	WeightStep  float64 `json:"weightStep"`
	Note        string  `json:"note"`
	Removed     bool    `json:"removed"`
}

// Workout is one row of the workouts table. Times are epoch milliseconds.
type Workout struct {
	ID         string  `json:"id"`
	RunID      string  `json:"runId"`
	StepID     string  `json:"stepId"`
	DayID      *string `json:"dayId"`
	StartedAt  int64   `json:"startedAt"`
	FinishedAt *int64  `json:"finishedAt"`
	Exercises  []Entry `json:"exercises"`
}

// Set is one row of the sets table. Rest is the seconds of rest after it.
type Set struct {
	ID         string  `json:"id"`
	WorkoutID  string  `json:"workoutId"`
	ExerciseID string  `json:"exerciseId"`
	Number     int     `json:"number"`
	Weight     float64 `json:"weight"`
	Reps       int     `json:"reps"`
	At         int64   `json:"at"`
	Rest       int     `json:"rest"`
}

// Load is a weight and the reps at it.
type Load struct {
	Weight float64 `json:"weight"`
	Reps   int     `json:"reps"`
}

// Place is a set by its exercise and number.
type Place struct {
	ExerciseID string `json:"exerciseId"`
	Number     int    `json:"number"`
}

// Past is an exercise's sets in one earlier workout.
type Past struct {
	WorkoutID string
	At        int64 // when its first set was done
	Sets      []Set // by number
}

// Rest is a running rest.
type Rest struct {
	Place
	StartedAt int64 `json:"startedAt"`
	Seconds   int   `json:"seconds"`
	EndsAt    int64 `json:"endsAt"`
}

const (
	kindWord = "Workout" // the kind word in a step's note
	nextUp   = "next"
)

// top is the largest item of a by order, or nil.
func top[T any](a []T, order func(x, y T) int) *T {
	if len(a) == 0 {
		return nil
	}
	m := slices.MaxFunc(a, order)
	return &m
}

func filter[T any](a []T, keep func(T) bool) []T {
	out := []T{}
	for _, x := range a {
		if keep(x) {
			out = append(out, x)
		}
	}
	return out
}

func byNumber(x, y Set) int { return cmp.Compare(x.Number, y.Number) }
func byAt(x, y Set) int     { return cmp.Or(cmp.Compare(x.At, y.At), byNumber(x, y)) }

// WorkoutOf is rule 1: "next", a day's id, or "" when the step is no workout.
func WorkoutOf(workout, note string) string {
	if workout == "" && hasKindWord(note) {
		return nextUp
	}
	return workout
}

func hasKindWord(note string) bool {
	word, _, _ := strings.Cut(note, " · ")
	return strings.TrimSpace(word) == kindWord
}

// NextDay is rule 2: the day after the one finished last, or "" with no days.
func NextDay(days []Day, workouts []Workout) string {
	line := filter(days, func(d Day) bool { return !d.Removed })
	if len(line) == 0 {
		return ""
	}
	slices.SortFunc(line, func(x, y Day) int { return cmp.Or(cmp.Compare(x.Order, y.Order), cmp.Compare(x.ID, y.ID)) })
	place := func(w Workout) int {
		return slices.IndexFunc(line, func(d Day) bool { return w.DayID != nil && d.ID == *w.DayID })
	}
	last := top(filter(workouts, func(w Workout) bool { return w.FinishedAt != nil && place(w) >= 0 }), func(x, y Workout) int {
		return cmp.Or(cmp.Compare(*x.FinishedAt, *y.FinishedAt), cmp.Compare(x.ID, y.ID))
	})
	if last == nil {
		return line[0].ID
	}
	return line[(place(*last)+1)%len(line)].ID
}

// DayFor is rule 2: the chosen day when it is in line, else the next one.
func DayFor(which string, days []Day, workouts []Workout) string {
	if slices.ContainsFunc(days, func(d Day) bool { return d.ID == which && !d.Removed }) {
		return which
	}
	return NextDay(days, workouts)
}

// Today is rule 3: the workout's list with what was done beside it added, and room for every set done.
func Today(exercises []Entry, sets []Set) []Entry {
	out := append([]Entry{}, exercises...)
	done := slices.Clone(sets)
	slices.SortFunc(done, func(x, y Set) int { return cmp.Or(cmp.Compare(x.At, y.At), cmp.Compare(x.ExerciseID, y.ExerciseID)) })
	for _, s := range done {
		i := slices.IndexFunc(out, func(e Entry) bool { return e.ExerciseID == s.ExerciseID })
		if i < 0 {
			i = len(out)
			out = append(out, Entry{ExerciseID: s.ExerciseID})
		}
		out[i].Sets = max(out[i].Sets, s.Number)
	}
	return out
}

// UpNext is rule 4: the set that is up, or nil when all are done. exercises is Today's list.
func UpNext(exercises []Entry, sets []Set) *Place {
	place := func(s Set) int {
		return slices.IndexFunc(exercises, func(e Entry) bool { return e.ExerciseID == s.ExerciseID })
	}
	from := 0
	if l := top(sets, func(x, y Set) int {
		return cmp.Or(cmp.Compare(x.At, y.At), cmp.Compare(place(x), place(y)), byNumber(x, y))
	}); l != nil {
		from = max(0, place(*l))
	}
	for i := range exercises {
		e := exercises[(from+i)%len(exercises)]
		for n := 1; n <= e.Sets && !e.Skipped; n++ {
			if !slices.ContainsFunc(sets, func(s Set) bool { return s.ExerciseID == e.ExerciseID && s.Number == n }) {
				return &Place{e.ExerciseID, n}
			}
		}
	}
	return nil
}

// History is rule 5: the exercise in every other workout before a time, newest first.
func History(exerciseID string, sets []Set, workoutID string, before int64) []Past {
	in := map[string]*Past{}
	for _, s := range sets {
		if s.ExerciseID != exerciseID || s.WorkoutID == workoutID {
			continue
		}
		p := in[s.WorkoutID]
		if p == nil {
			p = &Past{WorkoutID: s.WorkoutID, At: s.At}
			in[s.WorkoutID] = p
		}
		p.At, p.Sets = min(p.At, s.At), append(p.Sets, s)
	}
	out := []Past{}
	for _, p := range in {
		if p.At < before {
			slices.SortFunc(p.Sets, byNumber)
			out = append(out, *p)
		}
	}
	slices.SortFunc(out, func(x, y Past) int {
		return cmp.Or(cmp.Compare(y.At, x.At), cmp.Compare(y.WorkoutID, x.WorkoutID))
	})
	return out
}

// Start is rule 6: what a set starts at. The weight never goes up by itself.
func Start(number int, today, last []Set) Load {
	l := top(filter(last, func(s Set) bool { return s.Number <= number }), byNumber)
	if l == nil && len(last) > 0 {
		first := slices.MinFunc(last, byNumber)
		l = &first
	}
	t := top(today, byAt)
	out := Load{Reps: 10}
	if w := cmp.Or(t, l); w != nil {
		out.Weight = w.Weight
	}
	if r := cmp.Or(l, t); r != nil {
		out.Reps = r.Reps
	}
	return out
}

func (a Load) beats(b Load) bool {
	return a.Weight > b.Weight || a.Weight == b.Weight && a.Reps > b.Reps
}

// Best is rule 7: the heaviest weight, then the most reps at it, or nil.
func Best(sets []Set) *Load {
	var best *Load
	for _, s := range sets {
		if l := (Load{s.Weight, s.Reps}); best == nil || l.beats(*best) {
			best = &l
		}
	}
	return best
}

// BestYet is rule 7: whether set beats everything before it. earlier is the exercise's sets in earlier workouts.
func BestYet(set Set, today, earlier []Set) bool {
	others := filter(today, func(s Set) bool { return s.Number != set.Number })
	return len(earlier) > 0 && Load{set.Weight, set.Reps}.beats(*Best(append(others, earlier...)))
}

// Beaten is rule 8: more weight than last time, or the same with more reps in all.
func Beaten(today, last []Set) bool {
	inAll := func(sets []Set) (l Load) {
		for _, s := range sets {
			l.Weight, l.Reps = max(l.Weight, s.Weight), l.Reps+s.Reps
		}
		return l
	}
	return len(today) > 0 && len(last) > 0 && inAll(today).beats(inAll(last))
}

// RestNow is rule 9: the rest that runs at now, or nil. sets are one workout's.
func RestNow(sets []Set, now int64) *Rest {
	s := top(sets, func(x, y Set) int { return cmp.Or(cmp.Compare(x.At, y.At), cmp.Compare(x.ID, y.ID)) })
	if s == nil {
		return nil
	}
	ends := s.At + int64(s.Rest)*1000
	if now >= ends {
		return nil
	}
	return &Rest{Place{s.ExerciseID, s.Number}, s.At, s.Rest, ends}
}

// Merge is rule 10: the live sets of changes that came in any order, by id. The store does the same in Latest.
func Merge(changes []store.Change) []Set {
	win := map[string]store.Change{}
	for _, c := range changes {
		if w, ok := win[c.ID]; !ok || cmp.Or(cmp.Compare(c.UpdatedAt, w.UpdatedAt), cmp.Compare(c.DeviceID, w.DeviceID)) > 0 {
			win[c.ID] = c
		}
	}
	out := []Set{}
	for id, c := range win {
		s := Set{}
		if !c.Deleted && json.Unmarshal(c.Data, &s) == nil {
			s.ID = id
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(x, y Set) int { return cmp.Compare(x.ID, y.ID) })
	return out
}

// tables are the rows this module checks; each gives the first field that is wrong, or "".
var tables = map[string]func(json.RawMessage) (string, error){
	"workout_days": rule(func(d Day) string {
		return first("id", d.ID != "", "name", text(d.Name, 1, 60), "order", d.Order >= 0, "exercises", list(d.Exercises))
	}),
	"exercises": rule(func(e Exercise) string {
		return first("id", e.ID != "", "name", text(e.Name, 1, 60), "restSeconds", in(e.RestSeconds, 0, 5999), "weightStep", half(e.WeightStep, .5, 100), "note", text(e.Note, 0, 200))
	}),
	"workouts": rule(func(w Workout) string {
		return first("runId", w.RunID != "", "stepId", w.StepID != "", "id", w.ID == w.RunID+":"+w.StepID, "startedAt", w.StartedAt > 0,
			"finishedAt", w.FinishedAt == nil || *w.FinishedAt > 0, "exercises", list(w.Exercises))
	}),
	"sets": rule(func(s Set) string {
		return first("workoutId", s.WorkoutID != "", "exerciseId", s.ExerciseID != "", "number", in(s.Number, 1, 99), "id", s.ID == setID(s),
			"weight", half(s.Weight, 0, 2000), "reps", in(s.Reps, 1, 999), "at", s.At > 0, "rest", in(s.Rest, 0, 5999))
	}),
}

func rule[T any](check func(T) string) func(json.RawMessage) (string, error) {
	return func(data json.RawMessage) (string, error) {
		var v T
		if err := json.Unmarshal(data, &v); err != nil {
			return "", err
		}
		return check(v), nil
	}
}

// Valid gives the first field of a row that breaks the contract's tables, or "".
func Valid(table string, row json.RawMessage) string {
	field, err := tables[table](row)
	if wrong := (*json.UnmarshalTypeError)(nil); errors.As(err, &wrong) && wrong.Field != "" {
		return wrong.Field
	}
	if err != nil {
		return "not a row of " + table
	}
	return field
}

// first is the first name whose test failed: name, ok, name, ok, ...
func first(pairs ...any) string {
	for i := 0; i < len(pairs); i += 2 {
		if !pairs[i+1].(bool) {
			return pairs[i].(string)
		}
	}
	return ""
}

func in(v, lo, hi int) bool { return v >= lo && v <= hi }

func half(v, lo, hi float64) bool { return v >= lo && v <= hi && v*2 == math.Trunc(v*2) }

func text(s string, lo, hi int) bool {
	return utf8.RuneCountInString(strings.TrimSpace(s)) >= lo && utf8.RuneCountInString(s) <= hi
}

// list checks a day's or a workout's exercises: a list, and each exercise in it once.
func list(es []Entry) bool {
	seen := map[string]bool{}
	for _, e := range es {
		if e.ExerciseID == "" || seen[e.ExerciseID] || !in(e.Sets, 1, 99) {
			return false
		}
		seen[e.ExerciseID] = true
	}
	return es != nil && len(es) <= 40
}
