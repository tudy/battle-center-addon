package routines

// Routine triggers (contract/routines/triggers.md, row UX3b): a Home Assistant change starts a routine on its own,
// or asks first. The rules are pure functions that run the contract's cases; Triggers feeds them the mirror's lines.

import (
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
)

const (
	startsTable = "routine_starts"
	flapMs      = 120000     // rule 2: the same start does not fire twice within 2 minutes
	askKeepMs   = 30 * 60000 // rule 3: an unanswered "Start?" card is cleared after 30 minutes
	hubDevice   = "hub"
	sourceName  = "Routines"
)

// Start is one row of routine_starts.
type Start struct {
	ID        string            `json:"id"`
	RoutineID string            `json:"routineId"`
	Kind      string            `json:"kind"`
	Args      map[string]string `json:"args"`
}

// Change is one mirror state line: From is "" when the entity was new.
type Change struct {
	EntityID string
	From, To string
	At       int64
}

// TellTo is one entry of a routine's tellOn.
type TellTo struct {
	To       string `json:"to"`
	EntityID string `json:"entityId,omitempty"`
	TTS      string `json:"tts,omitempty"`
}

// Breath is a breathe step's pacing, whole seconds.
type Breath struct {
	In   int `json:"in"`
	Hold int `json:"hold"`
	Out  int `json:"out"`
}

// ValidStart is rule 1.
func ValidStart(s Start) string {
	switch {
	case s.ID == "":
		return "id"
	case s.RoutineID == "":
		return "routineId"
	}
	switch s.Kind {
	case "arrive", "leave":
		if !strings.HasPrefix(s.Args["person"], "person.") {
			return "person"
		}
	case "sun":
		if e := s.Args["event"]; e != "sunset" && e != "sunrise" {
			return "event"
		}
	case "entity":
		if !strings.Contains(s.Args["entityId"], ".") {
			return "entityId"
		}
		if s.Args["to"] == "" {
			return "to"
		}
	default:
		return "kind"
	}
	return ""
}

func gone(state string) bool { return state == "unknown" || state == "unavailable" }

// Fires is rule 2.
func Fires(s Start, c Change, lastFiredAt int64) bool {
	if c.From == c.To || gone(c.From) || gone(c.To) {
		return false
	}
	if lastFiredAt > 0 && c.At-lastFiredAt < flapMs {
		return false
	}
	switch s.Kind {
	case "arrive":
		return c.EntityID == s.Args["person"] && c.To == "home"
	case "leave":
		return c.EntityID == s.Args["person"] && c.From == "home"
	case "sun":
		if c.EntityID != "sun.sun" {
			return false
		}
		if s.Args["event"] == "sunset" {
			return c.From == "above_horizon" && c.To == "below_horizon"
		}
		return c.From == "below_horizon" && c.To == "above_horizon"
	case "entity":
		from, hasFrom := s.Args["from"]
		return c.EntityID == s.Args["entityId"] && c.To == s.Args["to"] && (!hasFrom || c.From == from)
	}
	return false
}

// Decide is rule 3: skip, busy, run or ask.
func Decide(r Routine, calendarState string, running bool) string {
	switch {
	case r.SkipCalendar != nil && calendarState == "on":
		return "skip"
	case running:
		return "busy"
	case r.Start == "auto":
		return "run"
	}
	return "ask"
}

func hasHA(as []Action, domain string) bool {
	for _, a := range as {
		var args struct {
			Domain string `json:"domain"`
		}
		if a.Kind == "ha.service" && json.Unmarshal(a.Args, &args) == nil && (domain == "" || args.Domain == domain) {
			return true
		}
	}
	return false
}

// ValidStep is rule 4.
func ValidStep(s Step) string {
	switch s.Kind {
	case "", "timer", "wait":
	case "checklist":
		if len(s.Items) < 1 || len(s.Items) > 12 {
			return "items"
		}
		for _, it := range s.Items {
			if n := len([]rune(it)); n < 1 || n > 60 {
				return "items"
			}
		}
	case "reminder":
		if strings.TrimSpace(s.Note) == "" {
			return "note"
		}
	case "house":
		if !hasHA(s.Actions, "") {
			return "actions"
		}
	case "music":
		if !hasHA(s.Actions, "media_player") {
			return "actions"
		}
	case "breathe":
		b := s.Breath
		if b == nil || b.In < 2 || b.In > 10 || b.Out < 2 || b.Out > 10 || b.Hold < 0 || b.Hold > 10 {
			return "breath"
		}
	default:
		return "kind"
	}
	return ""
}

func tellList(r Routine) []TellTo {
	if r.TellOn == nil {
		return []TellTo{{To: "phone"}}
	}
	return *r.TellOn
}

// ValidOptions is rule 5.
func ValidOptions(r Routine) string {
	if r.Start != "" && r.Start != "auto" && r.Start != "ask" {
		return "start"
	}
	t := tellList(r)
	if len(t) > 4 {
		return "tellOn"
	}
	seen := map[string]bool{}
	for _, e := range t {
		switch e.To {
		case "phone", "tablet", "watch":
		case "sonos":
			if !strings.HasPrefix(e.EntityID, "media_player.") || !strings.HasPrefix(e.TTS, "tts.") {
				return "tellOn"
			}
		default:
			return "tellOn"
		}
		if seen[e.To] {
			return "tellOn"
		}
		seen[e.To] = true
	}
	if r.SkipCalendar != nil && !strings.HasPrefix(*r.SkipCalendar, "calendar.") {
		return "skipCalendar"
	}
	return ""
}

// enc percent-encodes everything but A-Z a-z 0-9 - _ . ~ (QueryEscape leaves those and writes a space as +).
func enc(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// doorRequest is one door call: the kind and its args.
type doorRequest struct {
	Kind string         `json:"kind"`
	Args map[string]any `json:"args"`
}

// Tell is rule 6: the devices that sound or buzz, and one Sonos announcement request per sonos entry.
func Tell(r Routine, text string) (alert []string, requests []doorRequest) {
	alert, requests = []string{}, []doorRequest{}
	for _, e := range tellList(r) {
		if e.To != "sonos" {
			alert = append(alert, e.To)
			continue
		}
		requests = append(requests, doorRequest{Kind: "ha.service", Args: map[string]any{
			"domain": "media_player", "service": "play_media", "entityId": []string{e.EntityID},
			"data": map[string]any{"media_content_id": "media-source://tts/" + e.TTS + "?message=" + enc(text),
				"media_content_type": "music", "announce": true}}})
	}
	return alert, requests
}

// Triggers starts routines from Home Assistant changes. Feed it every mirror line with Line.
type Triggers struct {
	s    *store.Store
	d    *actions.Door
	f    *feed.Feed
	now  func() time.Time
	zone func() *time.Location

	mu    sync.Mutex
	state map[string]string // the last state of every entity seen; "" = never seen
	fired map[string]int64  // start id -> when it last fired
	asks  map[string]int64  // ask card id -> when to clear it
}

// NewTriggers makes the trigger runner. zone gives the house time zone (for the run's date); nil means local time.
func NewTriggers(s *store.Store, d *actions.Door, f *feed.Feed, zone func() *time.Location) *Triggers {
	if zone == nil {
		zone = func() *time.Location { return time.Local }
	}
	return &Triggers{s: s, d: d, f: f, now: time.Now, zone: zone,
		state: map[string]string{}, fired: map[string]int64{}, asks: map[string]int64{}}
}

// Line is the mirror subscriber. A snapshot only records states (a reconnect or a restart starts nothing); a state
// line becomes a Change and starts what fires. It never blocks the mirror for long: store reads are local.
func (t *Triggers) Line(l mirror.Line) {
	switch l.Type {
	case "snapshot":
		t.mu.Lock()
		t.state = make(map[string]string, len(l.States))
		for _, e := range l.States {
			t.state[e.EntityID] = e.State
		}
		t.mu.Unlock()
	case "state":
		to := ""
		if l.State != nil {
			to = *l.State
		}
		t.mu.Lock()
		from := t.state[l.EntityID]
		if l.State == nil {
			delete(t.state, l.EntityID)
		} else {
			t.state[l.EntityID] = to
		}
		t.mu.Unlock()
		if l.State != nil {
			t.change(Change{EntityID: l.EntityID, From: from, To: to, At: l.T})
		}
	case "tick":
		t.sweep(l.T)
		t.schedules(l.T)
	}
}

func (t *Triggers) change(c Change) {
	starts, err := load[Start](t.s, startsTable)
	if err != nil {
		log.Printf("routines: starts: %v", err)
		return
	}
	for _, st := range starts {
		t.mu.Lock()
		last := t.fired[st.ID]
		ok := ValidStart(st) == "" && Fires(st, c, last)
		if ok {
			t.fired[st.ID] = c.At
		}
		t.mu.Unlock()
		if ok {
			t.begin(st.ID, st.RoutineID, c.At)
		}
	}
}

// begin applies rule 3 for one fired start (or a schedule time) of a routine.
func (t *Triggers) begin(key, routineID string, at int64) {
	sn, err := read(t.s)
	if err != nil {
		log.Printf("routines: read: %v", err)
		return
	}
	r, ok := sn.routine(routineID)
	if !ok || ValidOptions(r) != "" {
		return
	}
	cal := ""
	if r.SkipCalendar != nil {
		t.mu.Lock()
		cal = t.state[*r.SkipCalendar]
		t.mu.Unlock()
	}
	switch Decide(r, cal, currentRun(sn, at) != nil) {
	case "skip":
		t.post(cards.Card{ID: "routine-skip:" + routineID, Kind: cards.KindMessage, Lane: cards.LaneToday,
			Source: sourceName, Title: r.Name + " skipped: holiday"})
	case "busy":
		t.post(cards.Card{ID: "routine-skip:" + routineID, Kind: cards.KindMessage, Lane: cards.LaneToday,
			Source: sourceName, Title: r.Name + " didn't start: a routine is running"})
	case "run":
		t.run(sn, r, key, at)
	case "ask":
		t.ask(r, at)
	}
}

func (t *Triggers) post(c cards.Card) {
	if err := t.f.Post(c); err != nil {
		log.Printf("routines: post %s: %v", c.ID, err)
	}
}

// ask posts "Start {name}?" in Now; sweep clears it after 30 minutes.
func (t *Triggers) ask(r Routine, at int64) {
	alert, reqs := Tell(r, "Start "+r.Name+"?")
	id := fmt.Sprintf("ask:%s:%d", r.ID, at)
	args, _ := json.Marshal(map[string]string{"routineId": r.ID})
	t.post(cards.Card{ID: id, Kind: cards.KindMessage, Lane: cards.LaneNow, Source: sourceName, Title: "Start " + r.Name + "?",
		Actions: []cards.Action{{Label: "Start", Kind: "routine.start", Args: args}, {Label: "Not now", Kind: "dismiss", Args: json.RawMessage(`{}`)}},
		Alert:   alert})
	t.mu.Lock()
	t.asks[id] = at + askKeepMs
	t.mu.Unlock()
	t.announce(id, reqs)
}

// run writes the runs row itself (device "hub"), sends the first step's start actions through the door, and tells.
func (t *Triggers) run(sn snapshot, r Routine, key string, at int64) {
	steps := sn.stepsFor(r.ID)
	if len(steps) == 0 {
		return
	}
	run := Run{ID: fmt.Sprintf("hub:%s:%d", key, at), RoutineID: r.ID, Date: time.UnixMilli(at).In(t.zone()).Format("2006-01-02"),
		StartedAt: at, Device: hubDevice, CurrentStepID: &steps[0].ID, StepStartedAt: at}
	var err error
	if run.Lengths, err = Lengths(t.s, steps, run.Date, at); err != nil {
		log.Printf("routines: lengths %s: %v", run.ID, err) // it starts all the same, on the steps' own lengths
	}
	b, err := json.Marshal(run)
	if err == nil {
		_, err = t.s.Add([]store.Change{{Table: "runs", ID: run.ID, UpdatedAt: at, DeviceID: hubDevice, Data: b}})
	}
	if err != nil {
		log.Printf("routines: run %s: %v", run.ID, err)
		return
	}
	for i, a := range steps[0].Actions {
		if a.Phase == "start" {
			t.door(fmt.Sprintf("%s:a%d", run.ID, i), a.Kind, a.Args)
		}
	}
	alert, reqs := Tell(r, r.Name+" started")
	t.post(cards.Card{ID: "routine-started:" + r.ID, Kind: cards.KindMessage, Lane: cards.LaneToday, Source: sourceName,
		Title: r.Name + " started", Alert: alert})
	t.announce(run.ID, reqs)
}

func (t *Triggers) announce(key string, reqs []doorRequest) {
	for i, q := range reqs {
		args, _ := json.Marshal(q.Args)
		t.door(fmt.Sprintf("%s:tell%d", key, i), q.Kind, args)
	}
}

// door sends one action through the existing door, issued now (a replayed change is old; the door's 2-minute rule is about the request).
func (t *Triggers) door(key, kind string, args json.RawMessage) {
	status, detail, err := t.d.Run(key, kind, args, t.now().UnixMilli(), hubDevice)
	switch {
	case err != nil:
		log.Printf("routines: %s: %v", key, err)
	case status != "done":
		log.Printf("routines: %s: %s %s", key, status, detail)
	}
}

// sweep clears the ask cards whose 30 minutes are up (called on the recording's tick).
func (t *Triggers) sweep(now int64) {
	t.mu.Lock()
	var old []string
	for id, until := range t.asks {
		if now >= until {
			old = append(old, id)
			delete(t.asks, id)
		}
	}
	t.mu.Unlock()
	for _, id := range old {
		if err := t.f.Clear(id); err != nil {
			log.Printf("routines: clear %s: %v", id, err)
		}
	}
}
