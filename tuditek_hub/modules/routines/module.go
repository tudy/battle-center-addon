package routines

import (
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
)

// currentWindowMs is how far back a run still counts as the current one (contract: the last 6 hours).
const currentWindowMs = 6 * 60 * 60 * 1000

// load returns the live rows of a table: the newest change of each id, deleted ones left out, in seq order.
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
		if json.Unmarshal(c.Data, &v) != nil {
			store.Skip(c) // one bad row never takes the rest down
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

// snapshot is the live routine data at one moment. step_runs are not read: no call here needs them.
type snapshot struct {
	routines  []Routine
	steps     []Step
	schedules []Schedule
	runs      []Run
	starts    []Start
	today     map[string]int // step id: how long a Workout step lasts if started now; filled by withToday
}

// liftz is the one-step routine that the phone's Liftz runs for a workout started without one. It runs and syncs like any
// other, but no list, log or search names it.
const liftz = "liftz"

func read(s *store.Store) (snapshot, error) {
	var sn snapshot
	var err error
	if sn.routines, err = load[Routine](s, "routines"); err != nil {
		return sn, err
	}
	if sn.steps, err = load[Step](s, "steps"); err != nil {
		return sn, err
	}
	if sn.schedules, err = load[Schedule](s, "schedules"); err != nil {
		return sn, err
	}
	if sn.runs, err = load[Run](s, "runs"); err != nil {
		return sn, err
	}
	sn.starts, err = load[Start](s, startsTable)
	return sn, err
}

func (sn snapshot) routine(id string) (Routine, bool) {
	for _, r := range sn.routines {
		if r.ID == id {
			return r, true
		}
	}
	return Routine{}, false
}

// stepsFor returns a routine's steps sorted by order.
func (sn snapshot) stepsFor(id string) []Step {
	out := []Step{}
	for _, st := range sn.steps {
		if st.RoutineID == id {
			out = append(out, st)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}

// Lengths gives the seconds of the Workout steps among steps for a run that starts at now, on date, by step id.
// The workouts module sets it: it knows the days, and it already imports this package.
var Lengths = func(s *store.Store, steps []Step, date string, now int64) (map[string]int, error) { return nil, nil }

// withToday is the snapshot with the lengths of a run that starts at now, in now's own zone.
func (sn snapshot) withToday(s *store.Store, now time.Time) (snapshot, error) {
	var err error
	sn.today, err = Lengths(s, sn.steps, now.Format(time.DateOnly), now.UnixMilli())
	return sn, err
}

// Lasting is a step with another length. Its shortest length stays, unless that was the whole step or is now longer than it.
func Lasting(st Step, seconds int) Step {
	if st.MinSeconds >= st.Seconds || st.MinSeconds > seconds {
		st.MinSeconds = seconds
	}
	st.Seconds = seconds
	return st
}

// lasting gives each step the length lengths has for it.
func lasting(steps []Step, lengths map[string]int) []Step {
	out := []Step{}
	for _, st := range steps {
		if n, ok := lengths[st.ID]; ok {
			st = Lasting(st, n)
		}
		out = append(out, st)
	}
	return out
}

func (sn snapshot) schedulesFor(id string) []Schedule {
	out := []Schedule{}
	for _, sc := range sn.schedules {
		if sc.RoutineID == id {
			out = append(out, sc)
		}
	}
	return out
}

// lastRun is the newest run of a routine by start time, or nil.
func (sn snapshot) lastRun(id string) *Run {
	var best *Run
	for i := range sn.runs {
		r := &sn.runs[i]
		if r.RoutineID == id && (best == nil || r.StartedAt > best.StartedAt) {
			best = r
		}
	}
	return best
}

// routineView is one entry of GET /v1/routines.
type routineView struct {
	Routine   Routine    `json:"routine"`
	Steps     []Step     `json:"steps"`
	Schedules []Schedule `json:"schedules"`
	LastRun   *Run       `json:"lastRun"`
	Starts    []Start    `json:"starts"`    // UX3c: the routine_starts rows, not deleted
	SkipToday bool       `json:"skipToday"` // UX3c: rule 3's holiday test now
	// Lengths is the runs row's lengths for a run that starts now.
	Lengths map[string]int `json:"lengths,omitempty"`
}

// views builds GET /v1/routines. calState gives the mirror state of a calendar entity ("" when missing).
func views(sn snapshot, calState func(string) string) []routineView {
	out := []routineView{}
	for _, r := range sn.routines {
		starts := []Start{}
		for _, st := range sn.starts {
			if st.RoutineID == r.ID {
				starts = append(starts, st)
			}
		}
		lengths := map[string]int{}
		for _, st := range sn.stepsFor(r.ID) {
			if n, ok := sn.today[st.ID]; ok {
				lengths[st.ID] = n
			}
		}
		out = append(out, routineView{Routine: r, Lengths: lengths, Steps: sn.stepsFor(r.ID), Schedules: sn.schedulesFor(r.ID), LastRun: sn.lastRun(r.ID),
			Starts: starts, SkipToday: r.SkipCalendar != nil && calState(*r.SkipCalendar) == "on"})
	}
	return out
}

// current is GET /v1/routines/current: the run, with the numbers worked out at request time.
type current struct {
	Run
	RemainingSeconds int    `json:"remainingSeconds"`
	SlackSeconds     *int   `json:"slackSeconds"`
	EtaAt            int64  `json:"etaAt"`
	RoutineName      string `json:"routineName"`
	StepName         string `json:"stepName"`
	StepEmoji        string `json:"stepEmoji"`
}

// currentRun returns the newest unfinished, unabandoned run of a known routine started in the window, or nil.
func currentRun(sn snapshot, now int64) *Run {
	var run *Run
	for i := range sn.runs {
		r := &sn.runs[i]
		if r.FinishedAt != nil || r.Abandoned || r.StartedAt < now-currentWindowMs {
			continue
		}
		if _, ok := sn.routine(r.RoutineID); !ok {
			continue
		}
		if run == nil || r.StartedAt > run.StartedAt {
			run = r
		}
	}
	return run
}

// keptPlan is a run's plan in the run's order (rule 7): its routine's steps, optional ones Fit dropped, each with its planned seconds.
// The plan is Fit again from the run's available seconds (or its leave-by time, from the start).
func keptPlan(sn snapshot, run *Run) []Step {
	steps := lasting(sn.stepsFor(run.RoutineID), run.Lengths)
	avail := 0
	for _, st := range steps {
		avail += st.Seconds
	}
	if run.AvailableSeconds != nil {
		avail = *run.AvailableSeconds
	} else if run.LeaveByAt != nil {
		avail = secondsBetween(run.StartedAt, *run.LeaveByAt)
	}
	kept := []Step{}
	for i, f := range Fit(steps, avail).Steps {
		if !f.Dropped {
			st := steps[i]
			st.Seconds = f.Seconds
			kept = append(kept, st)
		}
	}
	return Order(kept, run.LaterIDs)
}

// indexOfStep is the index of the step with id in steps, or -1 (also for a nil id).
func indexOfStep(steps []Step, id *string) int {
	if id != nil {
		for i, st := range steps {
			if st.ID == *id {
				return i
			}
		}
	}
	return -1
}

// currentAt is GET /v1/routines/current: the current run with its numbers worked out at now, or nil.
// shortcut: the plan is recomputed on each read, not stored on the run, to keep the run row as the contract has it.
func currentAt(sn snapshot, now int64) *current {
	run := currentRun(sn, now)
	if run == nil {
		return nil
	}
	kept := keptPlan(sn, run)
	cur := indexOfStep(kept, run.CurrentStepID)
	rest, remaining := 0, 0
	for _, st := range kept[cur+1:] {
		rest += st.Seconds
	}
	if cur >= 0 {
		remaining = Remaining(kept[cur].Seconds, run.ExtraSeconds, run.StepStartedAt, run.PausedSeconds, run.PausedAt, now)
	}
	c := &current{Run: *run, RemainingSeconds: remaining, EtaAt: ETA(now, remaining, rest)}
	rt, _ := sn.routine(run.RoutineID)
	c.RoutineName = rt.Name
	for _, st := range kept {
		if run.CurrentStepID != nil && st.ID == *run.CurrentStepID {
			c.StepName, c.StepEmoji = st.Name, st.Emoji
		}
	}
	if run.LeaveByAt != nil {
		sl := Slack(*run.LeaveByAt, now, remaining, rest)
		c.SlackSeconds = &sl
	}
	return c
}

// planBody is the POST /v1/routines/{id}/plan input. Give availableSeconds, or leaveByAt with now.
type planBody struct {
	AvailableSeconds *int   `json:"availableSeconds"`
	LeaveByAt        *int64 `json:"leaveByAt"`
	Now              *int64 `json:"now"`
	RunID            string `json:"runId"` // the run it is for, with its own lengths; missing: one that starts now
}

// Routes serves GET /v1/routines, GET /v1/routines/current and POST /v1/routines/{id}/plan on mux.
// The caller registers them on the guarded mux, like the other modules' routes.
// h is the house (the Home Assistant mirror) that skipToday and GET /v1/routines/sources read; nil reads as empty.
func Routes(mux *http.ServeMux, s *store.Store, h House) {
	reply := func(w http.ResponseWriter, v any, err error) {
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	today := func() (snapshot, error) {
		sn, err := read(s)
		if err != nil {
			return sn, err
		}
		now := time.Now()
		if z, ok := h.(interface{ TimeZone() *time.Location }); ok {
			now = now.In(z.TimeZone())
		}
		return sn.withToday(s, now)
	}
	mux.HandleFunc("GET /v1/routines", func(w http.ResponseWriter, r *http.Request) {
		sn, err := today()
		reply(w, views(sn, calendarState(h)), err)
	})
	mux.HandleFunc("GET /v1/routines/sources", func(w http.ResponseWriter, r *http.Request) {
		reply(w, sourcesOf(h), nil)
	})
	mux.HandleFunc("GET /v1/routines/current", func(w http.ResponseWriter, r *http.Request) {
		sn, err := read(s)
		reply(w, currentAt(sn, time.Now().UnixMilli()), err)
	})
	mux.HandleFunc("POST /v1/routines/{id}/plan", func(w http.ResponseWriter, r *http.Request) {
		sn, err := today()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		id := r.PathValue("id")
		if _, ok := sn.routine(id); !ok {
			http.Error(w, "no such routine", 404)
			return
		}
		var b planBody
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var avail int
		switch {
		case b.AvailableSeconds != nil:
			avail = *b.AvailableSeconds
		case b.LeaveByAt != nil && b.Now != nil:
			avail = secondsBetween(*b.Now, *b.LeaveByAt)
		default:
			http.Error(w, "plan needs availableSeconds, or leaveByAt and now", 400)
			return
		}
		lengths := sn.today
		if b.RunID != "" {
			i := slices.IndexFunc(sn.runs, func(r Run) bool { return r.ID == b.RunID && r.RoutineID == id })
			if i < 0 {
				http.Error(w, "no such run", 404)
				return
			}
			lengths = sn.runs[i].Lengths
		}
		reply(w, Fit(lasting(sn.stepsFor(id), lengths), avail), nil)
	})
}
