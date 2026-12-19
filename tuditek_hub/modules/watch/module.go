// Package watch serves the hub's side of the Fenix 8 watch contract (contract/watch, version 8): the snapshot the
// watch shows (GET /v1/watch) and the presses it sends (POST /v1/watch/press). Routine presses go through
// routines.Press, the routines module's own action; an action press runs the current step's own action through the door.
package watch

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/home"
	"github.com/tudy/tuditek-hub/modules/routines"
)

// pressTable records every press id received, so a re-sent press is a duplicate and changes nothing.
const pressTable = "watch_presses"

// pressMu serialises the presses this module applies (routines.Press is a read then a write).
var pressMu sync.Mutex

// windowMs is how far back a run still counts as the current one (the same six hours as the routines module).
const windowMs = 6 * 60 * 60 * 1000

// Press is one message from the watch (contract/watch "Press").
type Press struct {
	ID       string `json:"id"`
	At       int64  `json:"at"`
	Kind     string `json:"kind"`
	StepID   string `json:"stepId"`
	ActionID string `json:"actionId"`
}

// snapshot is GET /v1/watch (contract/watch "Snapshot").
type snapshot struct {
	ID  string `json:"id"`
	At  int64  `json:"at"`
	Now struct {
		Count int `json:"count"`
		Done  int `json:"done"`
	} `json:"now"`
	NextTask *nextTask `json:"nextTask"`
	Streak   struct {
		Days int `json:"days"`
	} `json:"streak"`
	Routine *routineView `json:"routine"`
	Weather *weather     `json:"weather"`
	Parcels struct {
		Count int `json:"count"`
	} `json:"parcels"` // shortcut: deliveries are not built yet, always 0
	Home struct {
		Summary string  `json:"summary"`
		Lights  []light `json:"lights"`
	} `json:"home"`
	Sleep    *sleep    `json:"sleep"`
	Calendar *calendar `json:"calendar"`
	Alarm    *alarm    `json:"alarm"`
}

// stepView is one step of the routine (contract/watch "Snapshot"). Actions keep their index in the step's actions.
type stepView struct {
	ID            string       `json:"id"`
	Title         string       `json:"title"`
	StartSeconds  int          `json:"startSeconds"`
	LengthSeconds int          `json:"lengthSeconds"`
	Actions       []actionView `json:"actions"`
}

type actionView struct {
	Index int    `json:"index"`
	Label string `json:"label"`
}

type routineView struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Mode          string     `json:"mode"`
	Running       bool       `json:"running"`
	StartsAt      *int64     `json:"startsAt"`
	Steps         []stepView `json:"steps"`
	CurrentStepID *string    `json:"currentStepId"`
	StepStartedAt *int64     `json:"stepStartedAt"`
	PausedAt      *int64     `json:"pausedAt"`
}

type mod struct {
	s     *store.Store
	door  *actions.Door
	fd    *feed.Feed
	house home.Source
	now   func() time.Time
}

// Routes serves GET /v1/watch and POST /v1/watch/press on mux. Register it on the mux that sync.Routes guards.
func Routes(mux *http.ServeMux, s *store.Store, door *actions.Door, fd *feed.Feed, house home.Source) {
	mount(mux, &mod{s: s, door: door, fd: fd, house: house, now: time.Now})
}

func mount(mux *http.ServeMux, m *mod) {
	mux.HandleFunc("GET /v1/watch", m.snapshot)
	mux.HandleFunc("POST /v1/watch/press", m.press)
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// load returns the live rows of a table, the newest change of each id, deleted ones left out.
func load[T any](s *store.Store, tbl string) ([]T, error) {
	cs, err := s.Latest(tbl)
	if err != nil {
		return nil, err
	}
	out := []T{}
	for _, c := range cs {
		if c.Deleted {
			continue
		}
		var v T
		if err := json.Unmarshal(c.Data, &v); err != nil {
			return nil, fmt.Errorf("%s %s: %w", tbl, c.ID, err)
		}
		out = append(out, v)
	}
	return out, nil
}

// current returns the newest unfinished, unabandoned run of a known routine started in the window, or nil.
func current(rts []routines.Routine, runs []routines.Run, now int64) *routines.Run {
	var best *routines.Run
	for i := range runs {
		r := &runs[i]
		if r.FinishedAt != nil || r.Abandoned || r.StartedAt < now-windowMs || !knownRoutine(rts, r.RoutineID) {
			continue
		}
		if best == nil || r.StartedAt > best.StartedAt {
			best = r
		}
	}
	return best
}

func knownRoutine(rts []routines.Routine, id string) bool {
	for _, rt := range rts {
		if rt.ID == id {
			return true
		}
	}
	return false
}

func (m *mod) snapshot(w http.ResponseWriter, r *http.Request) {
	nowT := m.now()
	now := nowT.UnixMilli()
	rts, err := load[routines.Routine](m.s, "routines")
	if err != nil {
		reply(w, nil, err)
		return
	}
	steps, err := load[routines.Step](m.s, "steps")
	if err != nil {
		reply(w, nil, err)
		return
	}
	runs, err := load[routines.Run](m.s, "runs")
	if err != nil {
		reply(w, nil, err)
		return
	}
	scheds, err := load[routines.Schedule](m.s, "schedules")
	if err != nil {
		reply(w, nil, err)
		return
	}
	f, err := m.fd.Snapshot()
	if err != nil {
		reply(w, nil, err)
		return
	}
	snap := snapshot{ID: fmt.Sprintf("snap:%d", now), At: now}
	snap.Now.Count = len(f.Now)
	if run := current(rts, runs, now); run != nil {
		for _, rt := range rts {
			if rt.ID == run.RoutineID {
				snap.Routine = routineFor(rt, steps, scheds, nowT, run)
			}
		}
	} else if rt := dueSoon(rts, scheds, nowT); rt != nil {
		snap.Routine = routineFor(*rt, steps, scheds, nowT, nil)
	}
	if err := fill(&snap, m.s, m.house, now); err != nil {
		reply(w, nil, err)
		return
	}
	if err := fit(&snap); err != nil {
		reply(w, nil, err)
		return
	}
	reply(w, snap, nil)
}

// Snapshot size rule (contract/watch v7): Background.exit refuses about 8 KB, so the snapshot stays under 6000 bytes.
const (
	maxSnapshotBytes = 6000
	maxSteps         = 12
	maxText          = 32
)

func cut(s string) string {
	if r := []rune(s); len(r) > maxText {
		return string(r[:maxText])
	}
	return s
}

// fit shrinks snap to the size rule: steps before the current one go, at most maxSteps remain, step titles and action
// labels are cut to maxText characters, then weather.summary goes, then steps from the end (the current one stays).
func fit(snap *snapshot) error {
	if r := snap.Routine; r != nil {
		from := 0
		for i, st := range r.Steps {
			if r.CurrentStepID != nil && st.ID == *r.CurrentStepID {
				from = i
			}
		}
		r.Steps = r.Steps[from:]
		if len(r.Steps) > maxSteps {
			r.Steps = r.Steps[:maxSteps]
		}
		for i := range r.Steps {
			r.Steps[i].Title = cut(r.Steps[i].Title)
			for j := range r.Steps[i].Actions {
				r.Steps[i].Actions[j].Label = cut(r.Steps[i].Actions[j].Label)
			}
		}
	}
	for dropped := false; ; {
		b, err := json.Marshal(snap)
		if err != nil {
			return err
		}
		if len(b) <= maxSnapshotBytes {
			return nil
		}
		switch {
		case !dropped && snap.Weather != nil:
			snap.Weather.Summary, dropped = "", true
		case snap.Routine != nil && len(snap.Routine.Steps) > 1:
			snap.Routine.Steps = snap.Routine.Steps[:len(snap.Routine.Steps)-1]
		default:
			return nil // nothing left to cut
		}
	}
}

// dueWithin is how soon a routine's scheduled start must be to show as Starting soon (contract/watch v6).
const dueWithin = 30 * time.Minute

// routineFor builds the routine for the watch. With a run it is the running routine: its clock is the run's step
// start plus the paused time (contract rule 4), and the current step's length carries the run's extra seconds.
// With no run (nil) it is a routine Starting soon: running false, no step running.
func routineFor(rt routines.Routine, all []routines.Step, scheds []routines.Schedule, nowT time.Time, run *routines.Run) *routineView {
	mine := []routines.Step{}
	for _, st := range all {
		if st.RoutineID == rt.ID {
			mine = append(mine, st)
		}
	}
	sort.SliceStable(mine, func(i, j int) bool { return mine[i].Order < mine[j].Order })
	v := &routineView{ID: rt.ID, Name: rt.Name, Mode: rt.Mode, Running: run != nil, Steps: []stepView{}}
	if at, ok := nextStart(scheds, rt.ID, nowT); ok {
		ms := at.UnixMilli()
		v.StartsAt = &ms
	}
	start := 0
	for _, st := range mine {
		length := st.Seconds
		if run != nil && run.CurrentStepID != nil && *run.CurrentStepID == st.ID {
			length += run.ExtraSeconds
		}
		acts := []actionView{}
		for i, a := range st.Actions {
			acts = append(acts, actionView{Index: i, Label: actionLabel(a.Kind)})
		}
		v.Steps = append(v.Steps, stepView{ID: st.ID, Title: st.Name, StartSeconds: start, LengthSeconds: length, Actions: acts})
		start += length
	}
	if run != nil {
		v.CurrentStepID, v.PausedAt = run.CurrentStepID, run.PausedAt
		if run.CurrentStepID != nil {
			at := run.StepStartedAt + int64(run.PausedSeconds)*1000
			v.StepStartedAt = &at
		}
	}
	return v
}

// dueSoon returns the routine whose next scheduled start is within dueWithin of now (the earliest start first), or nil.
func dueSoon(rts []routines.Routine, scheds []routines.Schedule, nowT time.Time) *routines.Routine {
	var best *routines.Routine
	var bestAt time.Time
	for i := range rts {
		at, ok := nextStart(scheds, rts[i].ID, nowT)
		if !ok || at.Sub(nowT) > dueWithin {
			continue
		}
		if best == nil || at.Before(bestAt) {
			best, bestAt = &rts[i], at
		}
	}
	return best
}

// nextStart is the routine's next scheduled start today at or after now, read as HH:MM in now's zone; false if none.
func nextStart(scheds []routines.Schedule, routineID string, nowT time.Time) (time.Time, bool) {
	var best time.Time
	found := false
	for _, sc := range scheds {
		if sc.RoutineID != routineID || !hasDay(sc.Days, isoDay(nowT)) {
			continue
		}
		var h, mi int
		if _, err := fmt.Sscanf(sc.Time, "%d:%d", &h, &mi); err != nil || h > 23 || mi > 59 {
			continue
		}
		at := time.Date(nowT.Year(), nowT.Month(), nowT.Day(), h, mi, 0, 0, nowT.Location())
		if at.Before(nowT) {
			continue
		}
		if !found || at.Before(best) {
			best, found = at, true
		}
	}
	return best, found
}

// actionLabel names an action for the watch from its kind: "lights.off" is "Lights off".
func actionLabel(kind string) string {
	s := strings.ToLower(strings.ReplaceAll(kind, ".", " "))
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// isoDay is the ISO weekday (Monday = 1, Sunday = 7). Mirrors modules/routines, whose copy is unexported.
func isoDay(t time.Time) int {
	if d := int(t.Weekday()); d != 0 {
		return d
	}
	return 7
}

func hasDay(days []int, day int) bool {
	for _, d := range days {
		if d == day {
			return true
		}
	}
	return false
}

func (m *mod) press(w http.ResponseWriter, r *http.Request) {
	var p Press
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&p); err != nil || p.ID == "" {
		http.Error(w, "a press needs an id", 400)
		return
	}
	if !validKind(p) {
		http.Error(w, "press kind must be done, skip, pause, resume, plus2 or action; step presses need a stepId", 400)
		return
	}
	now := m.now().UnixMilli()
	recorded, err := live(m.s, p.ID)
	if err != nil {
		reply(w, nil, err)
		return
	}
	if recorded {
		reply(w, map[string]string{"status": "duplicate"}, nil)
		return
	}
	// Recorded before it is applied, so a re-send after a lost answer is a duplicate and never a second effect.
	b, err := json.Marshal(p)
	if err != nil {
		reply(w, nil, err)
		return
	}
	if _, err := m.s.Add([]store.Change{{Table: pressTable, ID: p.ID, UpdatedAt: now, DeviceID: "watch", Data: b}}); err != nil {
		reply(w, nil, err)
		return
	}
	status, err := m.apply(p)
	if err != nil {
		// The press did not apply, so its record is removed: a re-send must be applied, not swallowed as a duplicate.
		// A newer tombstone (deleted row) on the same id is what live() reads.
		if _, terr := m.s.Add([]store.Change{{Table: pressTable, ID: p.ID, UpdatedAt: now, DeviceID: "watch-undo", Deleted: true, Data: b}}); terr != nil {
			err = fmt.Errorf("%w (and the press record could not be removed: %v)", err, terr)
		}
	}
	reply(w, map[string]string{"status": status}, err)
}

// live reports whether a press id is recorded and not removed again (a tombstone after a failed apply).
func live(s *store.Store, id string) (bool, error) {
	cs, err := s.Latest(pressTable)
	if err != nil {
		return false, err
	}
	for _, c := range cs {
		if c.ID == id {
			return !c.Deleted, nil
		}
	}
	return false, nil
}

func validKind(p Press) bool {
	switch p.Kind {
	case "action":
		return p.ActionID != ""
	case "done", "skip", "pause", "resume", "plus2":
		return p.StepID != ""
	}
	return false
}

// apply runs one press. A routine press returns routines.Press's answer: ok, ended (the step is no longer
// running, so nothing changes) or none (no running routine). A home action returns the door's status.
func (m *mod) apply(p Press) (string, error) {
	// Press reads the run and writes it back, so two presses must not interleave.
	pressMu.Lock()
	defer pressMu.Unlock()
	if p.Kind == "action" {
		return m.runAction(p)
	}
	kind := p.Kind
	if kind == "plus2" {
		kind = "add"
	}
	return routines.Press(m.s, "watch", kind, p.StepID, p.At)
}

// runAction runs the step's own action for an action press. ActionID is "<stepId>:<index>" (contract/watch v5):
// the index is the action's place in that step's actions, and the step must belong to the current run's routine.
// An unknown step or index is refused; no running run is "none". The door key is runId:stepId:watch:index.
func (m *mod) runAction(p Press) (string, error) {
	rts, err := load[routines.Routine](m.s, "routines")
	if err != nil {
		return "", err
	}
	runs, err := load[routines.Run](m.s, "runs")
	if err != nil {
		return "", err
	}
	run := current(rts, runs, m.now().UnixMilli())
	if run == nil {
		return "none", nil
	}
	i := strings.LastIndex(p.ActionID, ":")
	if i < 0 {
		return "refused", nil
	}
	stepID := p.ActionID[:i]
	idx, err := strconv.Atoi(p.ActionID[i+1:])
	if err != nil {
		return "refused", nil
	}
	steps, err := load[routines.Step](m.s, "steps")
	if err != nil {
		return "", err
	}
	for _, st := range steps {
		if st.RoutineID != run.RoutineID || st.ID != stepID {
			continue
		}
		if idx < 0 || idx >= len(st.Actions) {
			return "refused", nil
		}
		a := st.Actions[idx]
		return m.door.Submit(fmt.Sprintf("%s:%s:watch:%d", run.ID, stepID, idx), a.Kind, a.Args, p.At, "watch")
	}
	return "refused", nil
}
