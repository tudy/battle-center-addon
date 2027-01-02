package routines

// VF5: the hub plays a run to its end (contract/routines, "Presses"). A device sends what was pressed on which step; the
// hub applies it only while that step runs, does what the house has to do, ticks the habit and answers the run as it is.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
	hubsync "github.com/tudy/tuditek-hub/core/sync"
	"github.com/tudy/tuditek-hub/modules/tasks"
)

const (
	webDevice  = "web"
	moreOrLess = 120             // add and less, seconds
	shortest   = 15              // less never makes a step shorter than this, seconds
	fireWait   = 2 * time.Second // how long a press waits for the house before it answers; the rest shows on the next look
)

// Timer is a timer that a step started (timer.start). EndsAt is epoch milliseconds; Rang once its card is posted.
type Timer struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	EndsAt int64  `json:"endsAt"`
	Rang   bool   `json:"rang,omitempty"`
}

// Press is one press on a run. StepID is the step that the screen shows as running; for skip also one still to come.
type Press struct {
	ID     string `json:"id"` // the same press sent again is applied once
	Type   string `json:"type"`
	StepID string `json:"stepId"`
	To     string `json:"to"`    // later: the step to go on with; empty is the next one
	House  string `json:"house"` // again: one failed action ("stepId:phase:index"); empty is all of them
	At     int64  `json:"at"`
	Late   int64  `json:"late"` // how long ago it was pressed, milliseconds, when it could not be sent at once
}

var pressTypes = []string{"done", "skip", "add", "less", "pause", "resume", "later", "back", "stop", "again"}

// Apply is the press rule: run after p, the step_run p wrote, and the step whose step_run it took back ("" for none).
// steps is the run's plan in its order (rule 7), over its step_runs by step id. ok false: p changes nothing.
func Apply(run Run, steps []Step, over map[string]StepRun, p Press) (next Run, closed *StepRun, reopened string, ok bool) {
	next = run
	if run.FinishedAt != nil || run.Abandoned {
		return run, nil, "", false
	}
	if p.Type == "stop" {
		next.Abandoned = true
		return next, nil, "", true
	}
	cur := indexOfStep(steps, run.CurrentStepID)
	if cur < 0 {
		return run, nil, "", false
	}
	st, at := steps[cur], max(p.At, run.StepStartedAt)
	if run.PausedAt != nil {
		at = max(at, *run.PausedAt)
	}
	begin := func(id string) {
		next.CurrentStepID, next.StepStartedAt, next.PausedAt, next.PausedSeconds, next.ExtraSeconds = &id, at, nil, 0, 0
	}
	open := func(i int) bool { _, is := over[steps[i].ID]; return !is }
	after := func(i int) int { // the first step still to come after i, or -1
		for j := i + 1; j < len(steps); j++ {
			if open(j) {
				return j
			}
		}
		return -1
	}
	if p.StepID != st.ID {
		i := indexOfStep(steps, &p.StepID)
		if p.Type != "skip" || i <= cur || !open(i) {
			return run, nil, "", false
		}
		return run, &StepRun{ID: run.ID + ":" + p.StepID, RunID: run.ID, StepID: p.StepID, PlannedSeconds: steps[i].Seconds,
			ActualSeconds: steps[i].Seconds, Skipped: true, At: at}, "", true
	}
	active := st.Seconds + run.ExtraSeconds - Remaining(st.Seconds, run.ExtraSeconds, run.StepStartedAt, run.PausedSeconds, run.PausedAt, at)
	switch p.Type {
	case "add":
		next.ExtraSeconds += moreOrLess
	case "less":
		next.ExtraSeconds = min(run.ExtraSeconds, max(run.ExtraSeconds-moreOrLess, active-st.Seconds, shortest-st.Seconds))
	case "pause":
		if run.PausedAt != nil {
			return run, nil, "", false
		}
		next.PausedAt = &at
	case "resume":
		if run.PausedAt == nil {
			return run, nil, "", false
		}
		next.PausedSeconds, next.PausedAt = run.PausedSeconds+secondsBetween(*run.PausedAt, at), nil
	case "later":
		to := after(cur)
		if p.To != "" {
			to = indexOfStep(steps, &p.To)
		}
		if to <= cur || !open(to) {
			return run, nil, "", false
		}
		for i := cur; i < to; i++ {
			if i == cur || open(i) {
				id := steps[i].ID
				next.LaterIDs = append(slices.DeleteFunc(slices.Clone(next.LaterIDs), func(x string) bool { return x == id }), id)
			}
		}
		begin(steps[to].ID)
	case "back":
		if cur == 0 {
			return run, nil, "", false
		}
		was := over[steps[cur-1].ID]
		begin(steps[cur-1].ID)
		if was.StepID != "" && !was.Skipped { // its time so far counts on; a skipped one starts afresh
			next.StepStartedAt, next.ExtraSeconds = at-int64(was.ActualSeconds)*1000, was.ExtraSeconds
		}
		return next, nil, was.StepID, true
	case "done", "skip":
		closed = &StepRun{ID: run.ID + ":" + st.ID, RunID: run.ID, StepID: st.ID, PlannedSeconds: st.Seconds, ExtraSeconds: run.ExtraSeconds,
			ActualSeconds: active, Skipped: p.Type == "skip", At: at}
		if i := after(cur); i >= 0 {
			begin(steps[i].ID)
		} else {
			begin("")
			next.CurrentStepID, next.StepStartedAt, next.FinishedAt = nil, run.StepStartedAt, &at
		}
	default:
		return run, nil, "", false
	}
	return next, closed, "", true
}

// TicksHabit says whether a finished run ticks its routine's habit: at least percent of its steps were not skipped ("Counts
// as done from"), and never when every step was. A run whose steps were not kept counts.
func TicksHabit(skipped []bool, percent int) bool {
	did := 0
	for _, s := range skipped {
		if !s {
			did++
		}
	}
	return len(skipped) == 0 || did > 0 && did*100 >= percent*len(skipped)
}

// Player applies presses, plays the runs that no device plays, and keeps what the house did with them.
type Player struct {
	s    *store.Store
	d    *actions.Door
	f    *feed.Feed
	h    House
	now  func() time.Time
	zone func() *time.Location

	mu    sync.Mutex        // reading a run and writing it is one step
	seen  []string          // the newest press ids
	early map[string]string // what the house did for a run that has not arrived yet, by action key

	workMu sync.Mutex
	work   chan struct{} // closed when the newest piece of work for the house is done

	viewMu  sync.Mutex
	viewed  RunView
	viewSeq int64
}

// NewPlayer makes the player and listens at the door for what the house answered. zone nil means local time.
func NewPlayer(s *store.Store, d *actions.Door, f *feed.Feed, h House, zone func() *time.Location) *Player {
	if zone == nil {
		zone = func() *time.Location { return time.Local }
	}
	p := &Player{s: s, d: d, f: f, h: h, now: time.Now, zone: zone, early: map[string]string{}}
	was := d.After // VL5: the modes listen too
	d.After = func(key, kind, status, detail string) {
		if was != nil {
			was(key, kind, status, detail)
		}
		p.acted(key, kind, status, detail)
	}
	return p
}

// Register adds routine.retry, the button on the card of a house step that failed. args: {runId}.
func (p *Player) Register(reg *actions.Registry) {
	reg.Register("routine.retry", "hub", true, func(args json.RawMessage) error {
		var a struct{ RunID string }
		if json.Unmarshal(args, &a) != nil || a.RunID == "" {
			return errors.New("routine.retry needs runId")
		}
		p.queue(func() { p.again(a.RunID, "") }) // the door is held here, so the house is asked after it has answered
		return nil
	})
}

var errNoRun = errors.New("no such run")

// held is a run as it is now, and its newest row.
func (p *Player) held(id string) (Run, store.Change, error) {
	cs, err := p.s.Latest("runs")
	if err != nil {
		return Run{}, store.Change{}, err
	}
	for _, c := range cs {
		if c.ID == id && !c.Deleted {
			var run Run
			err := json.Unmarshal(c.Data, &run)
			return run, c, err
		}
	}
	return Run{}, store.Change{}, errNoRun
}

// row is run as a change after was: what an app put in the row and the hub does not know stays.
func row(run Run, was store.Change, at int64) (store.Change, error) {
	fields := map[string]json.RawMessage{}
	if len(was.Data) > 0 {
		if err := json.Unmarshal(was.Data, &fields); err != nil {
			return store.Change{}, err
		}
	}
	for _, k := range []string{"n", "house", "timers", "pressedAt", "lengths", "laterIds"} {
		delete(fields, k) // left out of the row when empty
	}
	b, err := json.Marshal(run)
	if err == nil {
		err = json.Unmarshal(b, &fields)
	}
	if err == nil {
		b, err = json.Marshal(fields)
	}
	return store.Change{Table: "runs", ID: run.ID, UpdatedAt: max(at, was.UpdatedAt+1), DeviceID: hubDevice, Data: b}, err
}

// stepRuns are a run's step_runs by step id.
func stepRuns(s *store.Store, runID string) (map[string]StepRun, error) {
	all, err := load[StepRun](s, "step_runs")
	out := map[string]StepRun{}
	for _, r := range all {
		if r.RunID == runID {
			out[r.StepID] = r
		}
	}
	return out, err
}

// Begin starts a routine on the hub and returns its run. One that is already under way is that run. id "" makes one up.
func (p *Player) Begin(routineID, id, device string, available *int, leaveBy *int64, at int64) (Run, error) {
	p.mu.Lock()
	sn, err := read(p.s)
	if err != nil {
		p.mu.Unlock()
		return Run{}, err
	}
	for _, r := range sn.runs {
		if r.RoutineID == routineID && r.FinishedAt == nil && !r.Abandoned && r.StartedAt >= at-currentWindowMs {
			p.mu.Unlock()
			return r, nil
		}
	}
	if id == "" {
		id = fmt.Sprintf("run-%x", p.now().UnixNano())
	}
	run := Run{ID: id, RoutineID: routineID, Date: time.UnixMilli(at).In(p.zone()).Format(time.DateOnly), StartedAt: at, Device: device,
		AvailableSeconds: available, LeaveByAt: leaveBy, StepStartedAt: at}
	run.N = number(sn.runs, run)
	if run.Lengths, err = Lengths(p.s, sn.stepsFor(routineID), run.Date, at); err != nil {
		log.Printf("routines: lengths %s: %v", run.ID, err) // it starts all the same, on the steps' own lengths
	}
	steps := keptPlan(sn, &run)
	if len(steps) == 0 {
		p.mu.Unlock()
		return Run{}, errors.New("no steps to play")
	}
	run.CurrentStepID = &steps[0].ID
	run.Timers = timersOf(run.Timers, steps[0], "start", at)
	c, err := row(run, store.Change{}, p.now().UnixMilli())
	if err == nil {
		_, err = p.s.Add([]store.Change{c})
	}
	p.mu.Unlock()
	if err == nil {
		p.wait(p.fire(run.ID, 0, due{steps[0], "start", false}))
	}
	return run, err
}

// number is the run's own among those of its routine on its date: 0 for the first, which reads as 1, then 2, 3.
func number(runs []Run, run Run) int {
	n := 0
	for _, r := range runs {
		if r.ID != run.ID && r.RoutineID == run.RoutineID && r.Date == run.Date {
			n = max(n, r.N, 1)
		}
	}
	if n == 0 {
		return 0
	}
	return n + 1
}

func timersOf(have []Timer, st Step, phase string, at int64) []Timer {
	for i, a := range st.Actions {
		var x struct {
			Label   string
			Minutes int
		}
		key := fmt.Sprintf("%s:%s:%d", st.ID, phase, i)
		if a.Kind != "timer.start" || a.Phase != phase || json.Unmarshal(a.Args, &x) != nil || x.Minutes < 1 ||
			slices.ContainsFunc(have, func(t Timer) bool { return t.Key == key }) {
			continue
		}
		if x.Label == "" {
			x.Label = "Timer"
		}
		have = append(slices.Clone(have), Timer{Key: key, Label: x.Label, EndsAt: at + int64(x.Minutes)*60000})
	}
	return have
}

// Press applies one press and waits a moment for the house, so that the answer mostly has what came of it.
func (p *Player) Press(runID string, e Press) error {
	if e.Type == "again" {
		_, _, err := p.held(runID)
		if err == nil {
			p.wait(p.queue(func() { p.again(runID, e.House) }))
		}
		return err
	}
	working, err := p.press(runID, e)
	p.wait(working)
	return err
}

// press is Press without the wait.
func (p *Player) press(runID string, e Press) (<-chan struct{}, error) {
	p.mu.Lock()
	fires, next, err := p.apply(runID, e)
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	working := p.fire(runID, e.Late, fires...)
	if next != nil {
		_, err = p.Begin(next.routine, "next:"+runID, next.device, nil, nil, next.at)
	}
	return working, err
}

// due is the actions of one phase of a step.
type due struct {
	step    Step
	phase   string
	skipped bool
}

type nextRun struct {
	routine, device string
	at              int64
}

// apply writes what a press changes, and gives what the house has to do and the routine that comes next. p.mu is held.
func (p *Player) apply(runID string, e Press) ([]due, *nextRun, error) {
	if e.ID != "" && slices.Contains(p.seen, e.ID) {
		return nil, nil, nil
	}
	run, was, err := p.held(runID)
	if err != nil {
		return nil, nil, err
	}
	sn, err := read(p.s)
	if err != nil {
		return nil, nil, err
	}
	over, err := stepRuns(p.s, runID)
	if err != nil {
		return nil, nil, err
	}
	steps := keptPlan(sn, &run)
	run.CurrentStepID = stillThere(run, steps, over)
	next, closed, reopened, ok := Apply(run, steps, over, e)
	if !ok {
		return nil, nil, nil
	}
	var fires []due
	cs := []store.Change{}
	now := p.now().UnixMilli()
	if closed != nil {
		b, err := json.Marshal(closed)
		if err != nil {
			return nil, nil, err
		}
		cs = append(cs, store.Change{Table: "step_runs", ID: closed.ID, UpdatedAt: now, DeviceID: hubDevice, Data: b})
		over[closed.StepID] = *closed
		st := steps[indexOfStep(steps, &closed.StepID)]
		if *run.CurrentStepID == closed.StepID { // a step skipped ahead of its turn never started
			next.Timers = timersOf(next.Timers, st, "end", closed.At)
			fires = append(fires, due{st, "end", closed.Skipped})
		}
	}
	if reopened != "" {
		cs = append(cs, store.Change{Table: "step_runs", ID: runID + ":" + reopened, UpdatedAt: now, DeviceID: hubDevice, Deleted: true})
	}
	if id := next.CurrentStepID; id != nil && *id != *run.CurrentStepID && reopened == "" {
		st := steps[indexOfStep(steps, id)]
		next.Timers = timersOf(next.Timers, st, "start", next.StepStartedAt)
		fires = append(fires, due{st, "start", false})
	}
	next.PressedAt = max(now, was.UpdatedAt+1)
	c, err := row(next, was, now)
	if err != nil {
		return nil, nil, err
	}
	if _, err = p.s.Add(append(cs, c)); err != nil {
		return nil, nil, err
	}
	if e.ID != "" {
		p.seen = append(p.seen, e.ID)
		p.seen = p.seen[max(0, len(p.seen)-500):]
	}
	if next.FinishedAt == nil {
		return fires, nil, nil
	}
	if err := p.tick(sn, next, over); err != nil {
		log.Printf("routines: habit of %s: %v", runID, err)
	}
	return fires, chained(next, steps), nil
}

// stillThere is the run's step, or the first one still to come when it was deleted from the routine.
func stillThere(run Run, steps []Step, over map[string]StepRun) *string {
	if run.FinishedAt != nil || indexOfStep(steps, run.CurrentStepID) >= 0 {
		return run.CurrentStepID
	}
	for i := range steps {
		if _, is := over[steps[i].ID]; !is {
			return &steps[i].ID
		}
	}
	return run.CurrentStepID
}

// chained is the routine that a finished run starts (routine.start), or nil.
func chained(run Run, steps []Step) *nextRun {
	for _, st := range steps {
		for _, a := range st.Actions {
			var x struct{ RoutineID string }
			if a.Kind == "routine.start" && a.Phase == "end" && json.Unmarshal(a.Args, &x) == nil && x.RoutineID != "" {
				device := hubDevice
				if run.Device == webDevice {
					device = webDevice
				}
				return &nextRun{x.RoutineID, device, *run.FinishedAt}
			}
		}
	}
	return nil
}

// tick ticks the habit of a finished run, when enough of it was done.
func (p *Player) tick(sn snapshot, run Run, over map[string]StepRun) error {
	r, ok := sn.routine(run.RoutineID)
	if !ok || r.TaskID == nil || *r.TaskID == "" {
		return nil
	}
	percent := 0
	prefs, err := load[struct {
		ID    string
		Value json.RawMessage
	}](p.s, "prefs")
	if err != nil {
		return err
	}
	for _, x := range prefs {
		if x.ID == "routineDoneAt" {
			json.Unmarshal(x.Value, &percent) // one it cannot read counts as any finish, as in the app
		}
	}
	skipped := []bool{}
	for _, o := range over {
		skipped = append(skipped, o.Skipped)
	}
	if !TicksHabit(skipped, percent) {
		return nil
	}
	id, at := run.ID+":routine", *run.FinishedAt
	fresh, err := tasks.Tick(p.s, id, *r.TaskID, at, hubDevice)
	if fresh {
		p.queue(func() {
			if err := tasks.Ticked(p.s, p.d, id, *r.TaskID, at); err != nil {
				log.Printf("routines: end actions of %s: %v", id, err)
			}
		})
	}
	return err
}

// queue does f after everything queued before it, so that the house gets a run's actions in their order and a slow house
// never holds up a press. The channel closes when f is done.
func (p *Player) queue(f func()) <-chan struct{} {
	p.workMu.Lock()
	defer p.workMu.Unlock()
	before, done := p.work, make(chan struct{})
	p.work = done
	go func() {
		defer close(done)
		if before != nil {
			<-before
		}
		f()
	}()
	return done
}

func (p *Player) wait(working <-chan struct{}) {
	if working == nil {
		return
	}
	select {
	case <-working:
	case <-time.After(fireWait):
	}
}

// fire queues a run's actions. late is how long ago they were due, in milliseconds: the house does nothing over 2 minutes old.
func (p *Player) fire(runID string, late int64, ds ...due) <-chan struct{} {
	issued := p.now().UnixMilli() - max(0, late)
	return p.queue(func() {
		for _, x := range ds {
			for i, a := range x.step.Actions {
				if a.Phase == x.phase && !(x.skipped && a.Kind == "task.complete") {
					p.do(runID, x.step.ID, i, a, issued, false)
				}
			}
		}
	})
}

// do sends one step action through the door, with the contract's key. retry: a person asked for it again. Timers and the next routine are the player's own.
func (p *Player) do(runID, stepID string, i int, a Action, issued int64, retry bool) {
	if a.Kind == "timer.start" || a.Kind == "routine.start" {
		return
	}
	key, args := fmt.Sprintf("%s:%s:%s:%d", runID, stepID, a.Phase, i), a.Args
	id := runID + ":" + stepID + ":task"
	var habit struct{ TaskID string }
	if a.Kind == "task.complete" && json.Unmarshal(a.Args, &habit) == nil {
		args, _ = json.Marshal(map[string]string{"id": id, "taskId": habit.TaskID})
	}
	status, detail, err := p.d.Run(key, a.Kind, args, issued, hubDevice)
	if retry && err == nil && status == "duplicate" {
		// It was sent once and never answered, so its key is used up. A person asked again: that is a new action.
		status, detail, err = p.d.Run(fmt.Sprintf("%s:again%d", key, issued), a.Kind, args, issued, hubDevice)
	}
	if err == nil && status == "done" && a.Kind == "task.complete" {
		err = tasks.Ticked(p.s, p.d, id, habit.TaskID, issued)
	}
	if err != nil {
		log.Printf("routines: %s: %v", key, err)
	} else if status != "done" {
		log.Printf("routines: %s: %s %s", key, status, detail)
	}
}

var (
	stepKey = regexp.MustCompile(`:(start|end):\d+$`)
	retried = regexp.MustCompile(`:again\d+$`)
)

// acted keeps what came of a step's action, whoever sent it: a device that plays the run itself sends the same keys.
func (p *Player) acted(key, kind, status, detail string) {
	key = retried.ReplaceAllString(key, "")
	if !stepKey.MatchString(key) || kind == "timer.start" || kind == "routine.start" {
		return
	}
	state := "done"
	if status == "refused" || status == "stale" || status == "unknown" {
		state = "failed"
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mark(key, state, status == "duplicate")
}

// mark writes what came of the action key in its run. known says it only if nothing is written yet. p.mu is held.
func (p *Player) mark(key, state string, known bool) {
	delete(p.early, key)
	runs, err := load[Run](p.s, "runs")
	if err != nil {
		log.Printf("routines: %s: %v", key, err)
		return
	}
	var id string
	for _, r := range runs {
		if strings.HasPrefix(key, r.ID+":") && len(r.ID) > len(id) {
			id = r.ID
		}
	}
	if id == "" { // the action came before its run: Minute tries it again
		if state == "failed" && len(p.early) < 200 {
			p.early[key] = state
		}
		return
	}
	run, was, err := p.held(id)
	at := key[len(id)+1:]
	if err != nil || run.House[at] == state || known && run.House[at] != "" {
		return
	}
	run.House = cloneWith(run.House, at, state)
	// One step after the row it was read from, so that a press made since still wins.
	c, err := row(run, was, 0)
	if err == nil {
		_, err = p.s.Add([]store.Change{c})
	}
	if err == nil {
		err = p.tellHouse(run)
	}
	if err != nil {
		log.Printf("routines: %s: %v", key, err)
	}
}

func cloneWith(m map[string]string, k, v string) map[string]string {
	out := map[string]string{k: v}
	for a, b := range m {
		if a != k {
			out[a] = b
		}
	}
	return out
}

// Failure is one thing that the house did not do. What names it ("Bedroom lights").
type Failure struct {
	Key  string `json:"key"`
	What string `json:"what"`
}

// failures are what the house did not do for a run, by key.
func (p *Player) failures(sn snapshot, run Run) []Failure {
	out := []Failure{}
	for key, state := range run.House {
		if state == "failed" {
			if st, i := actionAt(sn, run.RoutineID, key); i >= 0 { // one whose step is gone can't be tried again
				out = append(out, Failure{key, p.what(st, i)})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// actionAt is the step action that key ("stepId:phase:index") names, and where it stands; i is -1 when it is gone.
func actionAt(sn snapshot, routineID, key string) (st Step, i int) {
	for _, st := range sn.stepsFor(routineID) {
		for i, a := range st.Actions {
			if key == fmt.Sprintf("%s:%s:%d", st.ID, a.Phase, i) {
				return st, i
			}
		}
	}
	return Step{}, -1
}

// what names an action: the devices it is for, or the step.
func (p *Player) what(st Step, i int) string {
	var a struct {
		EntityID []string
		Mode     string
	}
	json.Unmarshal(st.Actions[i].Args, &a)
	switch {
	case a.Mode != "":
		return "Mode " + a.Mode
	case len(a.EntityID) == 0:
		return st.Name
	}
	names := map[string]string{}
	if p.h != nil {
		es, _, _ := p.h.Entities()
		for _, e := range es {
			names[e.EntityID], _ = e.Attributes["friendly_name"].(string)
		}
	}
	out := []string{}
	for _, id := range a.EntityID {
		n := names[id]
		if n == "" {
			n = strings.ReplaceAll(id[strings.Index(id, ".")+1:], "_", " ")
			n = strings.ToUpper(n[:min(1, len(n))]) + n[min(1, len(n)):]
		}
		out = append(out, n)
	}
	return strings.Join(out, ", ")
}

// tellHouse posts the one card of what the house did not do for a run, or clears it once all is done.
func (p *Player) tellHouse(run Run) error {
	sn, err := read(p.s)
	if err != nil {
		return err
	}
	id, fs := "routine-house:"+run.ID, p.failures(sn, run)
	if len(fs) == 0 {
		if had, err := p.s.Seen("feed", id, 0); err != nil || !had {
			return err
		}
		return p.f.Clear(id)
	}
	r, _ := sn.routine(run.RoutineID)
	title, body := r.Name+": "+fs[0].What+" didn't answer", ""
	if len(fs) > 1 {
		names := []string{}
		for _, f := range fs {
			names = append(names, f.What)
		}
		title, body = fmt.Sprintf("%s: %d things didn't answer", r.Name, len(fs)), strings.Join(names, ", ")
	}
	alert, _ := Tell(r, "")
	args, err := json.Marshal(map[string]string{"runId": run.ID})
	if err != nil {
		return err
	}
	return p.f.Post(cards.Card{ID: id, Kind: cards.KindMessage, Lane: cards.LaneNow, Source: sourceName, Title: title, Body: body, Alert: alert,
		Actions: []cards.Action{{Label: "Try again", Kind: "routine.retry", Args: args}, {Label: "Not now", Kind: "dismiss", Args: json.RawMessage(`{}`)}}})
}

// again asks the house once more for what it did not do: one action, or all of them.
func (p *Player) again(runID, only string) {
	run, _, err := p.held(runID)
	if err != nil {
		log.Printf("routines: again %s: %v", runID, err)
		return
	}
	sn, err := read(p.s)
	if err != nil {
		log.Printf("routines: again %s: %v", runID, err)
		return
	}
	for _, f := range p.failures(sn, run) {
		if st, i := actionAt(sn, run.RoutineID, f.Key); only == "" || only == f.Key {
			p.do(runID, st.ID, i, st.Actions[i], p.now().UnixMilli(), true)
		}
	}
	if run, _, err = p.held(runID); err == nil && len(p.failures(sn, run)) > 0 {
		err = p.tellHouse(run) // "Not now" or Done may have put the card away
	}
	if err != nil {
		log.Printf("routines: again %s: %v", runID, err)
	}
}

// Minute moves on every step that moves on by itself and whose time is up, in the runs that the hub plays: those it started
// and those of the web page, which may be closed. Steps for a person wait for a press on any device. It also rings timers.
func (p *Player) Minute(at int64) {
	p.mu.Lock()
	for key, state := range maps.Clone(p.early) {
		p.mark(key, state, false)
	}
	p.mu.Unlock()
	var working <-chan struct{}
	defer func() { p.wait(working) }()
	for range 200 { // a stop for a chain of routines that never ends
		runs, err := load[Run](p.s, "runs")
		if err != nil {
			log.Printf("routines: minute: %v", err)
			return
		}
		moved := false
		for _, r := range runs {
			if r.StartedAt < at-currentWindowMs || r.StartedAt > at {
				continue
			}
			p.ring(r, at)
			if r.Device != hubDevice && r.Device != webDevice || r.FinishedAt != nil || r.Abandoned || r.PausedAt != nil {
				continue
			}
			sn, err := read(p.s)
			if err != nil {
				log.Printf("routines: minute: %v", err)
				return
			}
			steps := keptPlan(sn, &r)
			i := indexOfStep(steps, r.CurrentStepID)
			if i < 0 || !steps[i].Auto {
				continue
			}
			up := r.StepStartedAt + int64(steps[i].Seconds+r.ExtraSeconds+r.PausedSeconds)*1000
			if up > at {
				continue
			}
			w, err := p.press(r.ID, Press{Type: "done", StepID: steps[i].ID, At: up, Late: at - up})
			if err != nil {
				log.Printf("routines: %s: %v", r.ID, err)
				continue
			}
			moved, working = true, w
		}
		if !moved {
			return
		}
	}
}

// ring posts a card for each timer of a run that is up.
func (p *Player) ring(r Run, at int64) {
	if !slices.ContainsFunc(r.Timers, func(t Timer) bool { return !t.Rang && t.EndsAt <= at }) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	sn, err := read(p.s)
	if err != nil {
		log.Printf("routines: timers of %s: %v", r.ID, err)
		return
	}
	run, was, err := p.held(r.ID)
	if err != nil {
		return
	}
	rt, _ := sn.routine(run.RoutineID)
	alert, _ := Tell(rt, "")
	run.Timers = slices.Clone(run.Timers)
	for i, t := range run.Timers {
		if !t.Rang && t.EndsAt <= at {
			run.Timers[i].Rang = true
			if err := p.f.Post(cards.Card{ID: "routine-timer:" + run.ID + ":" + t.Key, Kind: cards.KindMessage, Lane: cards.LaneNow,
				Source: sourceName, Title: t.Label + ": time is up", Alert: alert}); err != nil {
				log.Printf("routines: timer: %v", err)
			}
		}
	}
	c, err := row(run, was, 0)
	if err == nil {
		_, err = p.s.Add([]store.Change{c})
	}
	if err != nil {
		log.Printf("routines: timers of %s: %v", r.ID, err)
	}
}

// RunView is a run as a player draws it: GET /v1/routines/runs/{runId}, and the answer to every press.
type RunView struct {
	Run     Run        `json:"run"`
	Name    string     `json:"name"`
	Steps   []ViewStep `json:"steps"` // the run's order; one skipped ahead of its turn stands just before the running step
	Failed  []Failure  `json:"failed"`
	Ticked  bool       `json:"ticked"`  // the routine's habit was ticked
	NextRun string     `json:"nextRun"` // the run that started when this one ended, or ""
}

// ViewStep is one step of a RunView, with its planned seconds.
type ViewStep struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Emoji    string           `json:"emoji"`
	Seconds  int              `json:"seconds"`
	Optional bool             `json:"optional"`
	Auto     bool             `json:"auto"`
	Over     string           `json:"over,omitempty"`  // "done" or "skipped"
	Spent    int              `json:"spent,omitempty"` // of a step that is over: its actual seconds, and the extra ones given
	Extra    int              `json:"extra,omitempty"`
	Actions  jsonList[Action] `json:"actions"`
}

// View is a run as it is now. Nothing in it changes without a new row, so it is read once for each.
func (p *Player) View(id string) (RunView, error) {
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	_, seq, err := p.s.Since(math.MaxInt64) // no rows, only the newest seq
	if err != nil {
		return RunView{}, err
	}
	if p.viewed.Run.ID == id && p.viewSeq == seq {
		return p.viewed, nil
	}
	sn, err := read(p.s)
	if err != nil {
		return RunView{}, err
	}
	i := slices.IndexFunc(sn.runs, func(r Run) bool { return r.ID == id })
	if i < 0 {
		return RunView{}, errNoRun
	}
	run := sn.runs[i]
	over, err := stepRuns(p.s, id)
	if err != nil {
		return RunView{}, err
	}
	steps := keptPlan(sn, &run)
	run.CurrentStepID = stillThere(run, steps, over)
	r, _ := sn.routine(run.RoutineID)
	v := RunView{Run: run, Name: r.Name, Steps: []ViewStep{}, Failed: p.failures(sn, run)}
	var toCome []ViewStep
	cur := indexOfStep(steps, run.CurrentStepID)
	for j, st := range steps {
		x := ViewStep{ID: st.ID, Name: st.Name, Emoji: st.Emoji, Seconds: st.Seconds, Optional: st.Optional, Auto: st.Auto, Actions: st.Actions}
		if x.Actions == nil {
			x.Actions = []Action{}
		}
		if o, is := over[st.ID]; is && j != cur {
			x.Over, x.Spent, x.Extra = "done", o.ActualSeconds, o.ExtraSeconds
			if o.Skipped {
				x.Over = "skipped"
			}
		}
		if cur >= 0 && j >= cur && x.Over == "" {
			toCome = append(toCome, x)
		} else {
			v.Steps = append(v.Steps, x)
		}
	}
	v.Steps = append(v.Steps, toCome...)
	if v.Ticked, err = p.s.Seen("completions", id+":routine", 0); err != nil {
		return RunView{}, err
	}
	if slices.ContainsFunc(sn.runs, func(r Run) bool { return r.ID == "next:"+id }) {
		v.NextRun = "next:" + id
	}
	p.viewed, p.viewSeq = v, seq
	return v, nil
}

// Routes serves POST /v1/routines/{id}/start, GET /v1/routines/runs/{runId} and POST /v1/routines/runs/{runId}/press on the
// guarded mux.
func (p *Player) Routes(mux *http.ServeMux) {
	read := func(w http.ResponseWriter, r *http.Request, v any) bool {
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v)
		if err != nil {
			http.Error(w, err.Error(), 400)
		}
		return err == nil
	}
	answer := func(w http.ResponseWriter, id string) {
		v, err := p.View(id)
		if errors.Is(err, errNoRun) {
			http.Error(w, err.Error(), 404)
			return
		} else if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /v1/routines/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			AvailableSeconds *int
			LeaveByAt        *int64
			At               int64
		}
		if !read(w, r, &b) {
			return
		}
		sn, err := load[Routine](p.s, "routines")
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		id := r.PathValue("id")
		if !slices.ContainsFunc(sn, func(x Routine) bool { return x.ID == id }) {
			http.Error(w, "no such routine", 404)
			return
		}
		if b.At == 0 {
			b.At = p.now().UnixMilli()
		}
		run, err := p.Begin(id, "", webDevice, b.AvailableSeconds, b.LeaveByAt, b.At)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		answer(w, run.ID)
	})
	mux.HandleFunc("GET /v1/routines/runs/{runId}", func(w http.ResponseWriter, r *http.Request) { answer(w, r.PathValue("runId")) })
	mux.HandleFunc("POST /v1/routines/runs/{runId}/press", func(w http.ResponseWriter, r *http.Request) {
		var e Press
		if !read(w, r, &e) {
			return
		}
		if !slices.Contains(pressTypes, e.Type) {
			http.Error(w, "type is one of "+strings.Join(pressTypes, ", "), 400)
			return
		}
		if e.At == 0 {
			e.At = p.now().UnixMilli()
		}
		if err := p.Press(r.PathValue("runId"), e); errors.Is(err, errNoRun) {
			http.Error(w, err.Error(), 404)
			return
		} else if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		answer(w, r.PathValue("runId"))
	})
}

// Cards is a cards source: what of the routines waits for somebody now. The phone reads the cards, not the feed.
func (p *Player) Cards(time.Time) []cards.Card {
	snap, err := p.f.Snapshot()
	if err != nil {
		return nil // as in Cards
	}
	return slices.DeleteFunc(snap.Now, func(c cards.Card) bool { return c.Source != sourceName })
}

func init() { hubsync.Before(keepRuns) }

// keepRuns looks after the run rows that a device writes whole. What only the hub knows stays in the row, a second run of a
// day gets its number, and a row from before the last press here does not take the run back: the held row is written again.
func keepRuns(s *store.Store, batch []store.Change) ([]store.Change, error) {
	if !slices.ContainsFunc(batch, func(c store.Change) bool { return c.Table == "runs" && !c.Deleted }) {
		return batch, nil
	}
	rows, err := s.Latest("runs")
	if err != nil {
		return nil, err
	}
	held, runs := map[string]store.Change{}, map[string]Run{}
	note := func(c store.Change) {
		var run Run
		if !c.Deleted && json.Unmarshal(c.Data, &run) == nil {
			held[c.ID], runs[c.ID] = c, run
		}
	}
	for _, c := range rows {
		note(c)
	}
	out := []store.Change{}
	for _, c := range batch {
		var in Run
		var fields map[string]json.RawMessage
		if c.Table != "runs" || c.Deleted || json.Unmarshal(c.Data, &in) != nil || json.Unmarshal(c.Data, &fields) != nil || fields == nil {
			out = append(out, c)
			continue
		}
		was, known := runs[c.ID]
		in.N, in.House, in.Timers = was.N, was.House, was.Timers
		if !known {
			in.ID = c.ID
			in.N = number(slices.Collect(maps.Values(runs)), in)
		}
		for k, v := range map[string]any{"n": in.N, "house": in.House, "timers": in.Timers, "pressedAt": nil} {
			delete(fields, k)
			if b, err := json.Marshal(v); err != nil {
				return nil, err
			} else if t := string(b); t != "0" && t != "null" {
				fields[k] = b
			}
		}
		if c.Data, err = json.Marshal(fields); err != nil {
			return nil, err
		}
		out = append(out, c)
		h := held[c.ID]
		if known && (c.UpdatedAt < h.UpdatedAt || c.UpdatedAt == h.UpdatedAt && c.DeviceID < h.DeviceID) {
			continue // the held row is newer anyway
		}
		if known && stale(was, in) {
			h.UpdatedAt, h.DeviceID = c.UpdatedAt+1, hubDevice
			out, c = append(out, h), h
		}
		note(c)
	}
	return out, nil
}

// stale says that a device wrote in before it knew of the last press on was: an unfinished row whose step began before that
// press and is not the run's any more, or a stop of a run that is finished.
func stale(was, in Run) bool {
	if was.PressedAt == 0 || in.FinishedAt != nil {
		return false
	}
	if in.Abandoned {
		return was.FinishedAt != nil
	}
	over := was.FinishedAt != nil || was.Abandoned
	return in.StepStartedAt <= was.PressedAt && (over || in.CurrentStepID == nil || *in.CurrentStepID != *was.CurrentStepID)
}
