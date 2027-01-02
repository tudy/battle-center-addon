// Package workouts holds the workout data and rules defined in contract/workouts/README.md.
// Every copy of a rule (here, Kotlin in battle-center, Monkey C on the watch) passes contract/workouts/cases.json.
package workouts

import (
	"cmp"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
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
	// From version 2, each may be missing.
	Minutes      *int    `json:"minutes"`
	ShortMinutes *int    `json:"shortMinutes"`
	When         string  `json:"when"` // "line" (or missing), "1" (Monday) to "7", or "pick"
	Home         []Entry `json:"home"` // nil: the same list at home
}

// Entry is one exercise in a day's or a workout's list. Skipped is only a workout's.
type Entry struct {
	ExerciseID string `json:"exerciseId"`
	Sets       int    `json:"sets"`
	Skipped    bool   `json:"skipped"`
	// From version 2, each may be missing.
	Plan []Planned `json:"plan,omitempty"`
	Move *int      `json:"move,omitempty"` // seconds before the next exercise
	Pair bool      `json:"pair,omitempty"` // takes turns with the next one
}

// Planned is one set as it was set up. A nil weight or reps is not said yet.
type Planned struct {
	Kind   string   `json:"kind"`
	Weight *float64 `json:"weight"`
	Reps   *int     `json:"reps"`
	Rest   int      `json:"rest"`
	Short  bool     `json:"short,omitempty"`
}

// Plan is one row of the workout_plans table.
type Plan struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Start   *string `json:"start"` // "YYYY-MM-DD", or nil: not started
	Weeks   []Week  `json:"weeks"`
	Removed bool    `json:"removed"`
}

type Week struct {
	Name string   `json:"name"`
	Days []string `json:"days"`
}

// On is the moment a day is looked for: the local date, and the time in epoch milliseconds.
type On struct {
	Date string `json:"date"`
	Now  int64  `json:"now"`
}

// Exercise is one row of the exercises table.
type Exercise struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	RestSeconds int     `json:"restSeconds"`
	WeightStep  float64 `json:"weightStep"`
	Note        string  `json:"note"`
	Removed     bool    `json:"removed"`
	// From version 2, each may be missing.
	Count   string            `json:"count"` // "reps" (or missing) or "seconds"
	Load    string            `json:"load"`  // "weight" (or missing), "body" or "helped"
	Unit    string            `json:"unit"`  // "lb" (or missing) or "kg"
	Sides   bool              `json:"sides"`
	Muscles []string          `json:"muscles"`
	Helps   []string          `json:"helps"`
	Lib     *string           `json:"lib"`
	Places  map[string]string `json:"places"`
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
	Place      string  `json:"place"` // from version 2: "gym", "home" or missing
	Short      bool    `json:"short"` // from version 2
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
	Kind       string  `json:"kind"` // from version 2; missing is a work set
	Left       *int    `json:"left"` // from version 2: reps left, 3 is 3 or more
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
	warmup   = "warmup"
	helped   = "helped"
	atHome   = "home"
	dayMs    = 24 * 60 * 60 * 1000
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

// WeekOf is rule 11: the plan that is active on a date and its week, from 1, or nil.
func WeekOf(plans []Plan, date string) (*Plan, int) {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return nil, 0
	}
	p := top(filter(plans, func(p Plan) bool { return !p.Removed && p.Start != nil && *p.Start != "" && *p.Start <= date }), func(x, y Plan) int {
		return cmp.Or(cmp.Compare(*x.Start, *y.Start), cmp.Compare(x.ID, y.ID))
	})
	if p == nil {
		return nil, 0
	}
	start, err := time.Parse(time.DateOnly, *p.Start)
	week := int(day.Sub(start).Hours()/24)/7 + 1
	if err != nil || week > len(p.Weeks) {
		return nil, 0
	}
	return p, week
}

// NextDay is rule 2: today's weekday first, then one that was missed, else the day after the one finished last, or "" when no day comes up.
func NextDay(days []Day, workouts []Workout, plans []Plan, on On) string {
	all := filter(days, func(d Day) bool { return !d.Removed })
	slices.SortFunc(all, func(x, y Day) int { return cmp.Or(cmp.Compare(x.Order, y.Order), cmp.Compare(x.ID, y.ID)) })
	plan, week := WeekOf(plans, on.Date)
	if plan != nil {
		named := []Day{}
		for _, id := range plan.Weeks[week-1].Days {
			named = append(named, filter(all, func(d Day) bool { return d.ID == id })...)
		}
		all = named
	}
	done := filter(workouts, func(w Workout) bool { return w.FinishedAt != nil && w.DayID != nil })
	if date, err := time.Parse(time.DateOnly, on.Date); err == nil {
		// Days since the last weekday of it: 0 is today, below 0 is no weekday.
		since := func(d Day) int {
			if when, err := strconv.Atoi(d.When); err == nil && when >= 1 && when <= 7 {
				return (int(date.Weekday()) - when + 7) % 7
			}
			return -1
		}
		due := filter(all, func(d Day) bool {
			n := since(d)
			own := filter(done, func(w Workout) bool { return *w.DayID == d.ID })
			known := n == 0 || len(own) > 0
			if n > 0 && plan != nil {
				known = plan.Start != nil && *plan.Start <= date.AddDate(0, 0, -n).Format(time.DateOnly)
			}
			return n >= 0 && known && !slices.ContainsFunc(own, func(w Workout) bool { return on.Now-*w.FinishedAt < int64(n+1)*dayMs })
		})
		if len(due) > 0 {
			return slices.MinFunc(due, func(x, y Day) int { return cmp.Compare((7-since(x))%7, (7-since(y))%7) }).ID
		}
	}
	line := filter(all, func(d Day) bool { return d.When == "" || d.When == "line" || plan != nil && d.When == "pick" })
	if len(line) == 0 {
		return ""
	}
	place := func(w Workout) int { return slices.IndexFunc(line, func(d Day) bool { return d.ID == *w.DayID }) }
	last := top(filter(done, func(w Workout) bool { return place(w) >= 0 }), func(x, y Workout) int {
		return cmp.Or(cmp.Compare(*x.FinishedAt, *y.FinishedAt), cmp.Compare(x.ID, y.ID))
	})
	if last == nil {
		return line[0].ID
	}
	return line[(place(*last)+1)%len(line)].ID
}

// DayFor is rule 2: the chosen day when there is one, else the next one.
func DayFor(which string, days []Day, workouts []Workout, plans []Plan, on On) string {
	if slices.ContainsFunc(days, func(d Day) bool { return d.ID == which && !d.Removed }) {
		return which
	}
	return NextDay(days, workouts, plans, on)
}

// planned is an entry's set as it was set up: one past the end is like the last one. Nil without a plan.
func (e Entry) planned(number int) *Planned {
	if len(e.Plan) == 0 {
		return nil
	}
	return &e.Plan[min(number, len(e.Plan))-1]
}

// fitted gives an entry with a plan one planned set for each of its sets.
func (e Entry) fitted() Entry {
	if len(e.Plan) > 0 {
		plan := []Planned{}
		for n := 1; n <= e.Sets; n++ {
			plan = append(plan, *e.planned(n))
		}
		e.Plan = plan
	}
	return e
}

// DayList is rule 12: what a day has at a place, in full or short, without removed exercises.
func DayList(day Day, place string, short bool, removed func(id string) bool) []Entry {
	from, out := day.Exercises, []Entry{}
	if place == atHome && day.Home != nil {
		from = day.Home
	}
	for _, e := range from {
		if e = e.fitted(); short && len(e.Plan) > 0 {
			e.Plan = filter(e.Plan, func(p Planned) bool { return p.Short })
			e.Sets = len(e.Plan)
		}
		if e.Sets > 0 && !removed(e.ExerciseID) {
			out = append(out, e)
		} else if len(out) > 0 && !e.Pair {
			out[len(out)-1].Pair = false // its partner is gone
		}
	}
	if len(out) > 0 {
		out[len(out)-1].Pair = false
	}
	return out
}

// Today is rule 3: the workout's list with what was done beside it added, and room for every set done.
func Today(exercises []Entry, sets []Set) []Entry {
	out := append([]Entry{}, exercises...)
	done := slices.Clone(sets)
	slices.SortFunc(done, func(x, y Set) int { return cmp.Or(cmp.Compare(x.At, y.At), cmp.Compare(x.ExerciseID, y.ExerciseID)) })
	for _, s := range done {
		i := indexOf(out, s.ExerciseID)
		if i < 0 {
			if i = len(out); i > 0 {
				out[i-1].Pair = false
			}
			out = append(out, Entry{ExerciseID: s.ExerciseID})
		}
		out[i].Sets = max(out[i].Sets, s.Number)
	}
	for i := range out {
		out[i] = out[i].fitted()
	}
	return out
}

func indexOf(exercises []Entry, id string) int {
	return slices.IndexFunc(exercises, func(e Entry) bool { return e.ExerciseID == id })
}

// first and last places of the exercises that take turns with the one at i.
func groupStart(exercises []Entry, i int) int {
	for i > 0 && exercises[i-1].Pair {
		i--
	}
	return i
}

func groupEnd(exercises []Entry, i int) int {
	for i < len(exercises)-1 && exercises[i].Pair {
		i++
	}
	return i
}

// UpNext is rule 4: the set that is up, or nil when all are done. exercises is Today's list.
func UpNext(exercises []Entry, sets []Set) *Place {
	place := func(s Set) int { return indexOf(exercises, s.ExerciseID) }
	from := 0
	if l := top(sets, func(x, y Set) int {
		return cmp.Or(cmp.Compare(x.At, y.At), cmp.Compare(place(x), place(y)), byNumber(x, y))
	}); l != nil {
		from = groupStart(exercises, max(0, place(*l)))
	}
	var up *Place // the best so far of one group
	group := 0
	for k := range exercises {
		i := (from + k) % len(exercises)
		if up != nil && groupStart(exercises, i) != group {
			break
		}
		e := exercises[i]
		for n := 1; n <= e.Sets && !e.Skipped; n++ {
			if !slices.ContainsFunc(sets, func(s Set) bool { return s.ExerciseID == e.ExerciseID && s.Number == n }) {
				if up == nil || n < up.Number {
					up, group = &Place{e.ExerciseID, n}, groupStart(exercises, i)
				}
				break
			}
		}
	}
	return up
}

func isWarmup(s Set) bool { return s.Kind == warmup }

// counted leaves the warm-ups out: they never count for last time, best or the green arrow.
func counted(sets []Set) []Set { return filter(sets, func(s Set) bool { return !isWarmup(s) }) }

// History is rule 5: the exercise in every other workout before a time, newest first.
func History(exerciseID string, sets []Set, workoutID string, before int64) []Past {
	in := map[string]*Past{}
	for _, s := range counted(sets) {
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

// Start is rule 6: what a set starts at. e is its exercise in Today's list. No weight ever goes up by itself.
func Start(number int, today, last []Set, e Entry) Load {
	p := e.planned(number)
	if p != nil && p.Kind == warmup {
		today, last = filter(today, isWarmup), nil
	} else {
		today, last = counted(today), counted(last)
	}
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
	if p == nil {
		return out
	}
	if p.Weight != nil {
		out.Weight = *p.Weight
	}
	if p.Reps != nil {
		out.Reps = *p.Reps
	}
	// The set before it, of the same kind and planned at the same weight, was done at another weight: carry on at that one.
	if b := top(filter(today, func(s Set) bool { return s.Number < number }), byNumber); b != nil && cmp.Or(b.Kind, "work") == p.Kind {
		if was := e.planned(b.Number).Weight; was == p.Weight || was != nil && p.Weight != nil && *was == *p.Weight {
			out.Weight = b.Weight
		}
	}
	return out
}

// beats says whether a is better than b: more weight, or for a helped exercise less, then more reps.
func (a Load) beats(b Load, load string) bool {
	if a.Weight == b.Weight {
		return a.Reps > b.Reps
	}
	return (a.Weight > b.Weight) != (load == helped)
}

// Best is rule 7: the best weight, then the most reps at it, or nil. load is the exercise's.
func Best(sets []Set, load string) *Load {
	var best *Load
	for _, s := range counted(sets) {
		if l := (Load{s.Weight, s.Reps}); best == nil || l.beats(*best, load) {
			best = &l
		}
	}
	return best
}

// BestYet is rule 7: whether set beats everything before it. earlier is the exercise's sets in earlier workouts.
func BestYet(set Set, today, earlier []Set, load string) bool {
	others := filter(today, func(s Set) bool { return s.Number != set.Number })
	return !isWarmup(set) && len(counted(earlier)) > 0 && Load{set.Weight, set.Reps}.beats(*Best(append(others, earlier...), load), load)
}

// Beaten is rule 8: a better weight than last time, or the same with more reps in all.
func Beaten(today, last []Set, load string) bool {
	inAll := func(sets []Set) *Load {
		l := Best(sets, load)
		if l != nil {
			l.Reps = 0
			for _, s := range counted(sets) {
				l.Reps += s.Reps
			}
		}
		return l
	}
	t, l := inAll(today), inAll(last)
	return t != nil && l != nil && t.beats(*l, load)
}

// LengthOf is rule 13: the seconds a Workout step lasts with a day open (nil: none), in full or short.
func LengthOf(day *Day, short bool, seconds int) int {
	if day == nil {
		return seconds
	}
	minutes := day.Minutes
	if short {
		minutes = day.ShortMinutes
	}
	if minutes == nil {
		return seconds
	}
	return *minutes * 60
}

// RestAfter is rule 14: the seconds of rest to save with a set just done. sets has it already, exercises is Today's list.
func RestAfter(exerciseID string, number int, exercises []Entry, sets []Set, restSeconds int) int {
	next, i := UpNext(exercises, sets), indexOf(exercises, exerciseID)
	if next == nil {
		return 0
	}
	end := groupEnd(exercises, i)
	if move := exercises[end].Move; move != nil && groupEnd(exercises, indexOf(exercises, next.ExerciseID)) != end {
		return *move
	}
	if p := exercises[i].planned(number); p != nil {
		return p.Rest
	}
	return restSeconds
}

// AddsUp is rule 15: the seconds that all sets, rests and breaks take, one set taking setSeconds. Only ever shown.
func AddsUp(exercises []Entry, known []Exercise, setSeconds int) int {
	sets, total := []Set{}, 0
	for n := UpNext(exercises, sets); n != nil; n = UpNext(exercises, sets) {
		x := Exercise{}
		if i := slices.IndexFunc(known, func(k Exercise) bool { return k.ID == n.ExerciseID }); i >= 0 {
			x = known[i]
		}
		takes := setSeconds
		if p := exercises[indexOf(exercises, n.ExerciseID)].planned(n.Number); x.Count == "seconds" && p != nil && p.Reps != nil {
			takes = *p.Reps
		}
		sets = append(sets, Set{ExerciseID: n.ExerciseID, Number: n.Number, At: int64(len(sets) + 1)})
		total += takes + RestAfter(n.ExerciseID, n.Number, exercises, sets, x.RestSeconds)
	}
	return total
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
		return first("id", d.ID != "", "name", text(d.Name, 1, 60), "order", d.Order >= 0, "exercises", list(d.Exercises),
			"minutes", maybe(d.Minutes, 1, 300), "shortMinutes", maybe(d.ShortMinutes, 1, 300),
			"when", oneOf(d.When, "", "line", "1", "2", "3", "4", "5", "6", "7", "pick"), "home", d.Home == nil || list(d.Home))
	}),
	"exercises": rule(func(e Exercise) string {
		return first("id", e.ID != "", "name", text(e.Name, 1, 60), "restSeconds", in(e.RestSeconds, 0, 5999), "weightStep", half(e.WeightStep, .5, 100), "note", text(e.Note, 0, 200),
			"count", oneOf(e.Count, "", "reps", "seconds"), "load", oneOf(e.Load, "", "weight", "body", helped), "unit", oneOf(e.Unit, "", "lb", "kg"),
			"muscles", once(e.Muscles, 17, isMuscle), "helps", once(e.Helps, 17, isMuscle), "lib", e.Lib == nil || text(*e.Lib, 1, 100), "places", places(e.Places))
	}),
	"workouts": rule(func(w Workout) string {
		return first("runId", w.RunID != "", "stepId", w.StepID != "", "id", w.ID == w.RunID+":"+w.StepID, "startedAt", w.StartedAt > 0,
			"finishedAt", w.FinishedAt == nil || *w.FinishedAt > 0, "exercises", list(w.Exercises), "place", oneOf(w.Place, "", "gym", atHome))
	}),
	"sets": rule(func(s Set) string {
		return first("workoutId", s.WorkoutID != "", "exerciseId", s.ExerciseID != "", "number", in(s.Number, 1, 99), "id", s.ID == setID(s),
			"weight", half(s.Weight, 0, 2000), "reps", in(s.Reps, 1, 999), "at", s.At > 0, "rest", in(s.Rest, 0, 5999),
			"kind", s.Kind == "" || isKind(s.Kind), "left", maybe(s.Left, 0, 3))
	}),
	"workout_plans": rule(func(p Plan) string {
		start := p.Start == nil
		if !start {
			_, err := time.Parse(time.DateOnly, *p.Start)
			start = err == nil
		}
		return first("id", p.ID != "", "name", text(p.Name, 1, 60), "start", start, "weeks", p.Weeks != nil && len(p.Weeks) <= 52 && !slices.ContainsFunc(p.Weeks, func(w Week) bool {
			return !text(w.Name, 0, 60) || w.Days == nil || !once(w.Days, 40, func(id string) bool { return id != "" })
		}))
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

func maybe(v *int, lo, hi int) bool { return v == nil || in(*v, lo, hi) }

func oneOf(s string, words ...string) bool { return slices.Contains(words, s) }

func isKind(s string) bool { return oneOf(s, warmup, "work", "drop", "failure") }

// isMuscle knows the words of the exercise library, yuhonas/free-exercise-db.
func isMuscle(s string) bool {
	return oneOf(s, "abdominals", "abductors", "adductors", "biceps", "calves", "chest", "forearms", "glutes", "hamstrings", "lats",
		"lower back", "middle back", "neck", "quadriceps", "shoulders", "traps", "triceps")
}

// once checks a list of words, each in it once.
func once(words []string, most int, ok func(string) bool) bool {
	seen := map[string]bool{}
	for _, w := range words {
		if seen[w] || !ok(w) {
			return false
		}
		seen[w] = true
	}
	return len(words) <= most
}

func places(ps map[string]string) bool {
	for place, note := range ps {
		if !oneOf(place, "gym", atHome) || !text(note, 0, 200) {
			return false
		}
	}
	return true
}

// list checks a day's or a workout's exercises: a list, and each exercise in it once.
// A plan may be shorter or longer than sets: an older app changes only that number (rule 12).
func list(es []Entry) bool {
	seen := map[string]bool{}
	for _, e := range es {
		if e.ExerciseID == "" || seen[e.ExerciseID] || !in(e.Sets, 1, 99) || !maybe(e.Move, 0, 5999) || e.Plan != nil && !in(len(e.Plan), 1, 99) {
			return false
		}
		for _, p := range e.Plan {
			if !isKind(p.Kind) || p.Weight != nil && !half(*p.Weight, 0, 2000) || !maybe(p.Reps, 1, 999) || !in(p.Rest, 0, 5999) {
				return false
			}
		}
		seen[e.ExerciseID] = true
	}
	return es != nil && len(es) <= 40
}
