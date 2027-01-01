package workouts

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/routines"
)

// suite is contract/workouts/cases.json, which every copy of the rules must pass. Each group decodes its own fields.
func suite(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("../../contract/workouts/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

type kase struct {
	Name string
	Step struct {
		Note, Workout       string
		Seconds, MinSeconds int
	}
	Which      string
	Days       []Day
	Workouts   []Workout
	Exercises  []Entry
	Sets       []Set
	Set        Set
	Today      []Set
	Last       []Set
	Earlier    []Set
	Number     int
	ExerciseID string
	WorkoutID  string
	Before     int64
	Now        int64
	Changes    []store.Change
	Table      string
	Row        json.RawMessage
	// From version 2.
	Plans       []Plan
	On          On
	Date        string
	Plan        []Planned
	Load        string
	Day         *Day
	Place       string
	Short       bool
	Removed     []string
	RestSeconds int
	Known       []Exercise
	SetSeconds  int
	Expect      json.RawMessage
}

func TestRulesPassSharedCases(t *testing.T) {
	groups := map[string]func(k kase) any{
		"workoutOf": func(k kase) any { return orNil(WorkoutOf(k.Step.Workout, k.Step.Note)) },
		"nextDay":   func(k kase) any { return orNil(NextDay(k.Days, k.Workouts, k.Plans, k.On)) },
		"dayFor":    func(k kase) any { return orNil(DayFor(k.Which, k.Days, k.Workouts, k.Plans, k.On)) },
		"today":     func(k kase) any { return Today(k.Exercises, k.Sets) },
		"upNext":    func(k kase) any { return UpNext(k.Exercises, k.Sets) },
		"history": func(k kase) any {
			out := []map[string]any{}
			for _, h := range History(k.ExerciseID, k.Sets, k.WorkoutID, k.Before) {
				ns := []int{}
				for _, s := range h.Sets {
					ns = append(ns, s.Number)
				}
				out = append(out, map[string]any{"workoutId": h.WorkoutID, "at": h.At, "numbers": ns})
			}
			return out
		},
		"start":   func(k kase) any { return Start(k.Number, k.Today, k.Last, Entry{Plan: k.Plan}) },
		"best":    func(k kase) any { return Best(k.Sets, k.Load) },
		"bestYet": func(k kase) any { return BestYet(k.Set, k.Today, k.Earlier, k.Load) },
		"beaten":  func(k kase) any { return Beaten(k.Today, k.Last, k.Load) },
		"rest":    func(k kase) any { return RestNow(k.Sets, k.Now) },
		"valid":   func(k kase) any { return Valid(k.Table, k.Row) },
		"weekOf": func(k kase) any {
			p, week := WeekOf(k.Plans, k.Date)
			if p == nil {
				return nil
			}
			return map[string]any{"planId": p.ID, "week": week}
		},
		"dayList": func(k kase) any {
			return withoutSkipped(DayList(*k.Day, k.Place, k.Short, func(id string) bool { return slices.Contains(k.Removed, id) }))
		},
		"lengthOf": func(k kase) any {
			st := routines.Lasting(routines.Step{Seconds: k.Step.Seconds, MinSeconds: k.Step.MinSeconds}, LengthOf(k.Day, k.Short, k.Step.Seconds))
			return map[string]int{"seconds": st.Seconds, "minSeconds": st.MinSeconds}
		},
		"restAfter": func(k kase) any { return RestAfter(k.ExerciseID, k.Number, k.Exercises, k.Sets, k.RestSeconds) },
		"addsUp":    func(k kase) any { return AddsUp(k.Exercises, k.Known, k.SetSeconds) },
		"merge":     nil, // below, in every order
	}
	for name, raw := range suite(t) {
		if name == "version" {
			continue
		}
		fn, known := groups[name]
		if !known {
			t.Errorf("no copy of rule %q here", name)
		}
		var ks []kase
		if err := json.Unmarshal(raw, &ks); err != nil {
			t.Fatal(name, err)
		}
		for _, k := range ks {
			t.Run(name+"/"+k.Name, func(t *testing.T) {
				if name == "merge" {
					everyOrder(k.Changes, func(cs []store.Change) {
						got := []map[string]any{}
						for _, s := range Merge(cs) {
							got = append(got, map[string]any{"id": s.ID, "weight": s.Weight, "reps": s.Reps})
						}
						same(t, got, k.Expect)
					})
					return
				}
				same(t, fn(k), k.Expect)
			})
		}
	}
}

// withoutSkipped drops the field a day's list doesn't have.
func withoutSkipped(es []Entry) any {
	b, _ := json.Marshal(es)
	var out []map[string]any
	json.Unmarshal(b, &out)
	for _, e := range out {
		delete(e, "skipped")
	}
	return out
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// same compares got, as JSON, with want.
func same(t *testing.T, got any, want json.RawMessage) {
	t.Helper()
	b, _ := json.Marshal(got)
	var g, w any
	json.Unmarshal(b, &g)
	json.Unmarshal(want, &w)
	if !reflect.DeepEqual(g, w) {
		t.Errorf("got  %s\nwant %s", b, want)
	}
}

// everyOrder calls fn with every order of cs.
func everyOrder[T any](cs []T, fn func([]T)) {
	var walk func(i int)
	walk = func(i int) {
		if i == len(cs) {
			fn(append([]T{}, cs...))
			return
		}
		for j := i; j < len(cs); j++ {
			cs[i], cs[j] = cs[j], cs[i]
			walk(i + 1)
			cs[i], cs[j] = cs[j], cs[i]
		}
	}
	walk(0)
}
