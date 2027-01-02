package routines

// UX3c: what the routines builder needs from the hub (contract/routines/triggers.md): the pickers' sources, the
// holiday test for GET /v1/routines, the 400 on invalid rows, and the schedule-time auto start.

import (
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
)

// House is the Home Assistant mirror as the routines calls read it.
type House interface {
	Entities() ([]mirror.Entity, bool, int64)
}

func init() {
	refuse := func(rule func(json.RawMessage) string) func(json.RawMessage) error {
		return func(data json.RawMessage) error {
			if p := rule(data); p != "" {
				return sync.BadRequest(errors.New(p))
			}
			return nil
		}
	}
	// The rows a run is made of, and when a routine is due: read on every page, so they must be readable (VF14).
	sync.Shape[Run]("runs")
	sync.Shape[StepRun]("step_runs")
	sync.Shape[Schedule]("schedules")
	sync.Check(startsTable, refuse(func(d json.RawMessage) string {
		var v Start
		if json.Unmarshal(d, &v) != nil {
			return "start: not a routine start row"
		}
		return ValidStart(v)
	}))
	sync.Check("steps", refuse(func(d json.RawMessage) string {
		var v Step
		if json.Unmarshal(d, &v) != nil {
			return "step: not a step row"
		}
		return ValidStep(v)
	}))
	sync.Check("routines", refuse(func(d json.RawMessage) string {
		var v Routine
		if json.Unmarshal(d, &v) != nil {
			return "routine: not a routine row"
		}
		return ValidOptions(v)
	}))
}

// calendarState reads one entity's mirror state ("" when missing or no house).
func calendarState(h House) func(string) string {
	return func(id string) string {
		if h == nil {
			return ""
		}
		es, _, _ := h.Entities()
		for _, e := range es {
			if e.EntityID == id {
				return e.State
			}
		}
		return ""
	}
}

type pick struct {
	EntityID string `json:"entityId"`
	Name     string `json:"name"`
	State    string `json:"state,omitempty"`
}

// sources is GET /v1/routines/sources.
type sources struct {
	People    []pick `json:"people"`
	Sun       bool   `json:"sun"`
	Entities  []pick `json:"entities"`
	Calendars []pick `json:"calendars"`
}

func sourcesOf(h House) sources {
	out := sources{People: []pick{}, Entities: []pick{}, Calendars: []pick{}}
	if h == nil {
		return out
	}
	es, _, _ := h.Entities()
	for _, e := range es {
		name, _ := e.Attributes["friendly_name"].(string)
		if name == "" {
			name = e.EntityID
		}
		switch {
		case e.EntityID == "sun.sun":
			out.Sun = true
		case strings.HasPrefix(e.EntityID, "person."):
			out.People = append(out.People, pick{e.EntityID, name, e.State})
		case strings.HasPrefix(e.EntityID, "calendar."):
			out.Calendars = append(out.Calendars, pick{EntityID: e.EntityID, Name: name})
		default:
			out.Entities = append(out.Entities, pick{e.EntityID, name, e.State})
		}
	}
	return out
}

const (
	dueTable  = "routine_due"    // the hub's own: one row for each schedule time it dealt with, and "since"
	lookBack  = 12 * 3600 * 1000 // how far back a missed schedule time is looked for
	startLate = 15 * 60 * 1000   // a start missed by no more than this is made up for; a later one is asked about
)

// schedules starts every auto routine whose schedule time has come (rule 3). An ask routine's schedule stays the device's
// alarm. Each time is dealt with once, and that is kept, so a hub that was off in that minute still does it after.
// A schedule with no days never fires here, as on the device.
func (t *Triggers) schedules(at int64) {
	sn, err := read(t.s)
	if err != nil || len(sn.schedules) == 0 {
		return
	}
	dealt, err := load[struct {
		ID string
		At int64
	}](t.s, dueTable)
	if err != nil {
		log.Printf("routines: %s: %v", dueTable, err)
		return
	}
	since, had := int64(-1), map[string]bool{}
	for _, d := range dealt {
		had[d.ID] = true
		if d.ID == "since" {
			since = d.At
		}
	}
	if since < 0 { // the first minute ever: what was due before it is not missed
		since = at - 60000
		t.dealt("since", since)
	}
	rows, err := t.s.Latest("schedules")
	if err != nil {
		log.Printf("routines: schedules: %v", err)
		return
	}
	written := map[string]int64{}
	for _, c := range rows {
		written[c.ID] = c.UpdatedAt
	}
	day := time.UnixMilli(at).In(t.zone())
	for _, sc := range sn.schedules {
		r, ok := sn.routine(sc.RoutineID)
		hm, err := time.Parse("15:04", sc.Time)
		if !ok || r.Start != "auto" || err != nil {
			continue
		}
		for _, back := range []int{1, 0} {
			when := time.Date(day.Year(), day.Month(), day.Day()-back, hm.Hour(), hm.Minute(), 0, 0, day.Location())
			due, id := when.UnixMilli(), sc.ID+":"+when.Format(time.DateOnly)
			if due > at || due < at-lookBack || due <= since || due+60000 <= written[sc.ID] || had[id] || !hasDay(sc.Days, isoDay(when)) {
				continue
			}
			late := at - due
			if r.SkipCalendar != nil && late <= startLate && !t.seen() {
				continue // just started: whether today is a holiday is not known yet
			}
			t.dealt(id, at)
			if late <= startLate {
				t.begin("sched:"+sc.ID, r.ID, at)
			} else {
				t.missed(sn, r, sc, due)
			}
		}
	}
}

// seen says whether the house has told its states since the hub started.
func (t *Triggers) seen() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.state) > 0
}

func (t *Triggers) dealt(id string, at int64) {
	b, err := json.Marshal(map[string]any{"id": id, "at": at})
	if err == nil {
		_, err = t.s.Add([]store.Change{{Table: dueTable, ID: id, UpdatedAt: t.now().UnixMilli(), DeviceID: hubDevice, Data: b}})
	}
	if err != nil {
		log.Printf("routines: %s %s: %v", dueTable, id, err)
	}
}

// missed asks about a start that the hub was off for, unless the routine was played since or today is a holiday.
func (t *Triggers) missed(sn snapshot, r Routine, sc Schedule, due int64) {
	t.mu.Lock()
	holiday := r.SkipCalendar != nil && t.state[*r.SkipCalendar] == "on"
	t.mu.Unlock()
	if last := sn.lastRun(r.ID); holiday || last != nil && last.StartedAt >= due-startLate {
		return
	}
	alert, _ := Tell(r, "")
	args, _ := json.Marshal(map[string]string{"routineId": r.ID})
	t.post(cards.Card{ID: "routine-missed:" + sc.ID, Kind: cards.KindMessage, Lane: cards.LaneNow, Source: sourceName,
		Title: r.Name + " did not start at " + strings.TrimPrefix(sc.Time, "0"), Body: "The Hub was off at that time.", Alert: alert,
		Actions: []cards.Action{{Label: "Start now", Kind: "routine.start", Args: args}, {Label: "Not now", Kind: "dismiss", Args: json.RawMessage(`{}`)}}})
}
