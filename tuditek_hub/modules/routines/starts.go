package routines

// UX3c: what the routines builder needs from the hub (contract/routines/triggers.md): the pickers' sources, the
// holiday test for GET /v1/routines, the 400 on invalid rows, and the schedule-time auto start.

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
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

// schedules starts every auto routine whose schedule time is now (rule 3). An ask routine's schedule stays the
// device's alarm. The tick comes every minute; the 2-minute flap rule keeps a repeated tick from starting it twice.
// shortcut: a schedule with no days never fires here, as on the device; the hub misses a minute it was down for.
func (t *Triggers) schedules(at int64) {
	sn, err := read(t.s)
	if err != nil || len(sn.schedules) == 0 {
		return
	}
	tm := time.UnixMilli(at).In(t.zone())
	hm, wd := tm.Format("15:04"), int(tm.Weekday())
	if wd == 0 {
		wd = 7
	}
	for _, sc := range sn.schedules {
		r, ok := sn.routine(sc.RoutineID)
		if !ok || r.Start != "auto" || sc.Time != hm {
			continue
		}
		day := false
		for _, d := range sc.Days {
			day = day || d == wd
		}
		if !day {
			continue
		}
		key := "sched:" + sc.ID
		t.mu.Lock()
		last := t.fired[key]
		ok = last == 0 || at-last >= flapMs
		if ok {
			t.fired[key] = at
		}
		t.mu.Unlock()
		if ok {
			t.begin(key, r.ID, at)
		}
	}
}
