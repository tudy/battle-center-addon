package home

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/mode"
)

// The lists behind Good night, Away and Home again (contract/modes, "Lists"). The hub runs them, whoever asked: it does
// what is still to do, looks whether the house did it, says what did not answer, and can put it back.

const (
	comfortID = "select.ecobee_current_mode" // the Ecobee's comfort setting: home, away or sleep
	resumeID  = "button.ecobee_clear_hold"   // back to the Ecobee's own schedule
	before    = "hub_before"                 // the Home Assistant scene that holds the lights as they were
	listState = "home:list"                  // the last list, for its card and its Undo
	heldState = "home:held"                  // the comfort setting a list chose, while it stands
)

// mayCall is what a list may touch beside the Ecobee's comfort setting. Each is also on ha.service's own list.
var mayCall = []string{"light", "scene", "media_player", "fan", "vacuum", "button"}

// step is one line of a list.
type step struct {
	Key     string          `json:"key"`  // what Keep names
	Name    string          `json:"name"` // in "TV did not answer"
	Say     string          `json:"say"`  // in "TV off"
	Comfort string          `json:"comfort"`
	Entity  []string        `json:"entityId"` // ids, or patterns such as light.*
	Except  []string        `json:"except"`
	When    []string        `json:"when"` // only in these states; empty = in any but Want
	Service string          `json:"service"`
	Data    json.RawMessage `json:"data"`
	Want    []string        `json:"want"` // the states that say it is done; empty = there is nothing to look at
	Undo    string          `json:"undo"` // the service that takes it back
	Idle    int             `json:"idleMinutes"`
}

type list struct {
	Name  string   `json:"name"`
	Empty string   `json:"idle"` // what the card says when there was nothing to do; "" = no card then
	Steps []step   `json:"steps"`
	At    int64    `json:"at"` // when the mode was set
	By    string   `json:"by"`
	Keep  []string `json:"keep"`
}

type call struct {
	Domain  string          `json:"domain"`
	Service string          `json:"service"`
	Entity  []string        `json:"entityId"`
	Data    json.RawMessage `json:"data,omitempty"`
	name    string
	say     string
	want    []string
	lights  bool // looked at twice: a lamp its group does not hold is told by itself
}

type outcome struct {
	Name   string   `json:"name"`
	Empty  string   `json:"idle"`
	By     string   `json:"by"`
	At     int64    `json:"at"`
	Done   []string `json:"done"`
	Silent []string `json:"silent"`
	Lights []string `json:"lights"` // what the scene holds
	Undo   []call   `json:"undo"`
	Held   string   `json:"held"` // the comfort hold that stood before
}

// Lists runs them.
type Lists struct {
	ha    Caller
	house Source
	s     *store.Store
	now   func() time.Time
	look  time.Duration // how often it looks at the house
	again time.Duration // after this, lamps still on are told one by one
	most  time.Duration // after this, what still is not done did not answer
}

func NewLists(ha Caller, house Source, s *store.Store) *Lists {
	return &Lists{ha: ha, house: house, s: s, now: time.Now, look: 200 * time.Millisecond, again: 3 * time.Second, most: 10 * time.Second}
}

// Register adds home.run and home.undo, which the modes send.
func (l *Lists) Register(reg *actions.Registry) {
	reg.RegisterHouse("home.run", func(raw json.RawMessage) error {
		var x list
		if err := json.Unmarshal(raw, &x); err != nil {
			return err
		}
		for _, st := range x.Steps { // a device may send this too, and gets no further than ha.service lets it
			for _, id := range st.Entity {
				if !slices.Contains(mayCall, domain(id)) {
					return fmt.Errorf("a list may not touch %q", id)
				}
			}
		}
		return l.run(x)
	})
	reg.RegisterHouse("home.undo", func(raw json.RawMessage) error {
		var a struct {
			At int64 `json:"at"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		return l.undo(a.At)
	})
}

func (l *Lists) states() (map[string]mirror.Entity, bool) {
	ents, stale, _ := l.house.Entities()
	out := make(map[string]mirror.Entity, len(ents))
	for _, e := range ents {
		out[e.EntityID] = e
	}
	return out, !stale && l.ha != nil
}

func away(state string) bool { return state == "unavailable" || state == "unknown" }

func matches(id string, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool { ok, _ := path.Match(p, id); return ok })
}

// group is a Hue room or zone; one call to it does all its lamps.
func group(e mirror.Entity) bool { on, _ := e.Attributes["is_hue_group"].(bool); return on }

// lamps gives the ids and names a group holds.
func lamps(e mirror.Entity) []string {
	out := []string{}
	for _, k := range []string{"lights", "entity_id"} {
		all, _ := e.Attributes[k].([]any)
		for _, x := range all {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func in(e mirror.Entity, members []string) bool {
	name, _ := e.Attributes["friendly_name"].(string)
	return slices.Contains(members, e.EntityID) || name != "" && slices.Contains(members, name)
}

// left is the lights of a step that are on: all of them, and the fewest calls that reach them (groups, and the lamps in none).
func left(now map[string]mirror.Entity, st step) (all, short []string) {
	spared, grouped := []string{}, []string{}
	for id, e := range now {
		if matches(id, st.Except) && group(e) {
			spared = append(spared, lamps(e)...)
		}
	}
	on := []mirror.Entity{}
	for id, e := range now {
		if !matches(id, st.Entity) || matches(id, st.Except) || in(e, spared) || away(e.State) || slices.Contains(st.Want, e.State) {
			continue
		}
		on = append(on, e)
		if group(e) {
			grouped = append(grouped, lamps(e)...)
		}
	}
	for _, e := range on {
		all = append(all, e.EntityID)
		if group(e) || !in(e, grouped) {
			short = append(short, e.EntityID)
		}
	}
	slices.Sort(all)
	slices.Sort(short)
	return all, short
}

// idle says whether the PC of this button was last used that long ago. A PC that does not say is in use.
func idle(now map[string]mirror.Entity, button string, at time.Time, minutes int) bool {
	id := "sensor." + strings.TrimSuffix(strings.TrimPrefix(button, "button."), "_sleep") + "_last_active"
	last, err := time.Parse(time.RFC3339, now[id].State)
	return err == nil && at.Sub(last) >= time.Duration(minutes)*time.Minute
}

// plan is what is still to do, and what takes it back.
func plan(x list, now map[string]mirror.Entity, held string, at time.Time) (todo, undo []call, lights []string) {
	option := func(o string) json.RawMessage { b, _ := json.Marshal(map[string]string{"option": o}); return b }
	for _, st := range x.Steps {
		if slices.Contains(x.Keep, st.Key) {
			continue
		}
		c := call{Service: st.Service, Data: st.Data, name: st.Name, say: st.Say, want: st.Want}
		switch {
		case st.Comfort != "":
			was, ok := now[comfortID]
			if !ok || away(was.State) || now[ecobee].State == "off" {
				continue
			}
			resume := call{Domain: "button", Service: "press", Entity: []string{resumeID}}
			choose := call{Domain: "select", Service: "select_option", Entity: []string{comfortID}, Data: option(was.State)}
			back := now[resumeID]
			can := back.EntityID != "" && back.State != "unavailable"
			if st.Comfort == "schedule" {
				if held == "" || !can {
					continue
				}
				resume.name, resume.say = st.Name, st.Say
				todo, undo = append(todo, resume), append(undo, choose)
				continue
			}
			if was.State == st.Comfort {
				continue
			}
			c.Domain, c.Service, c.Entity, c.Data, c.want = "select", "select_option", []string{comfortID}, option(st.Comfort), []string{st.Comfort}
			if held == "" && can { // the schedule, not today's hour of it kept for ever
				undo = append(undo, resume)
			} else {
				undo = append(undo, choose)
			}
		case slices.Contains(st.Entity, "light.*"):
			on, short := left(now, st)
			if len(on) == 0 {
				continue
			}
			c.Entity, c.lights = short, true
			lights = append(lights, on...)
		default:
			for id, e := range now {
				if !matches(id, st.Entity) || e.State == "unavailable" || slices.Contains(st.Want, e.State) ||
					len(st.Want) > 0 && e.State == "unknown" || len(st.When) > 0 && !slices.Contains(st.When, e.State) ||
					st.Idle > 0 && !idle(now, id, at, st.Idle) {
					continue
				}
				c.Entity = append(c.Entity, id)
			}
			if len(c.Entity) == 0 {
				continue
			}
			if st.Undo != "" {
				undo = append(undo, call{Domain: domain(c.Entity[0]), Service: st.Undo, Entity: c.Entity, name: st.Name})
			}
			if domain(c.Entity[0]) == "scene" { // it changes the lamps the lights step spares
				for id, e := range now {
					if strings.HasPrefix(id, "light.") && !away(e.State) && slices.ContainsFunc(x.Steps, func(o step) bool { return matches(id, o.Except) }) {
						lights = append(lights, id)
					}
				}
			}
		}
		if c.Domain == "" {
			c.Domain = domain(c.Entity[0])
		}
		todo = append(todo, c)
	}
	// Each lamp by itself: a room set back as one would give all its lamps one colour.
	lights = slices.DeleteFunc(lights, func(id string) bool { return group(now[id]) })
	slices.Sort(lights)
	return todo, undo, slices.Compact(lights)
}

func domain(id string) string { d, _, _ := strings.Cut(id, "."); return d }

func (l *Lists) load() (o outcome) {
	if all, err := l.s.States(listState); err == nil && all[""] != nil {
		json.Unmarshal(all[""], &o)
	}
	return o
}

func (l *Lists) save(o outcome) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return l.s.SaveState(listState, b)
}

func (l *Lists) held() string {
	all, _ := l.s.States(heldState)
	return string(all[""])
}

// moved says whether the mode was set again since: then nobody waits for this list any more.
func (l *Lists) moved(at int64) bool {
	_, now, err := mode.Current(l.s)
	return err == nil && now != at
}

func (l *Lists) run(x list) error {
	o := outcome{Name: x.Name, Empty: x.Empty, By: x.By, At: x.At}
	now, ok := l.states()
	if !ok {
		o.Silent = []string{"Home Assistant"}
		return errors.Join(errors.New("home assistant is out of reach"), l.save(o))
	}
	held := l.held()
	o.Held = held
	todo, undo, lights := plan(x, now, held, l.now())
	if len(lights) > 0 {
		b, _ := json.Marshal(map[string]any{"scene_id": before, "snapshot_entities": lights})
		if err := l.ha.CallService("scene", "create", nil, b); err != nil {
			log.Printf("home: keep the lights as they are: %v", err) // the list goes on; Undo leaves the lights out
		} else {
			o.Lights = lights
		}
	}
	o.Undo = undo
	if err := l.save(o); err != nil { // before anything changes, so Undo also works when the hub stops halfway
		return err
	}
	o.Done, o.Silent = l.send(todo, func() (rest []string) {
		now, _ := l.states()
		for _, st := range x.Steps {
			if slices.Contains(st.Entity, "light.*") && !slices.Contains(x.Keep, st.Key) {
				on, _ := left(now, st)
				rest = append(rest, on...)
			}
		}
		return rest
	}, x.At)
	for _, c := range todo {
		if !slices.Contains(o.Silent, c.name) && (c.Domain == "select" || c.Entity[0] == resumeID) {
			chosen := ""
			if c.Domain == "select" {
				chosen = c.want[0]
			}
			if err := l.s.SaveState(heldState, []byte(chosen)); err != nil {
				return err
			}
		}
	}
	return l.save(o)
}

// send makes the calls side by side and looks until the house shows them, and gives what was done and what did not answer.
func (l *Lists) send(todo []call, lightsOn func() []string, at int64) (done, silent []string) {
	said := make([]error, len(todo))
	var wg sync.WaitGroup
	for i, c := range todo {
		wg.Add(1)
		go func() { defer wg.Done(); said[i] = l.ha.CallService(c.Domain, c.Service, c.Entity, c.Data) }()
	}
	wg.Wait()
	start, told := time.Now(), false
	shows := func(c call) bool {
		if c.lights {
			return len(lightsOn()) == 0
		}
		now, _ := l.states()
		return len(c.want) == 0 || !slices.ContainsFunc(c.Entity, func(id string) bool { return !slices.Contains(c.want, now[id].State) })
	}
	ok := make([]bool, len(todo))
	for {
		waits := false
		for i, c := range todo {
			if !ok[i] {
				ok[i] = len(c.want) == 0 && said[i] == nil || len(c.want) > 0 && shows(c)
				waits = waits || !ok[i] && len(c.want) > 0
			}
			if c.lights && !ok[i] && !told && time.Since(start) >= l.again {
				told = true
				if rest := lightsOn(); len(rest) > 0 {
					l.ha.CallService("light", "turn_off", rest, nil) // the look that follows says whether it helped
				}
			}
		}
		if !waits || time.Since(start) >= l.most || l.moved(at) {
			break
		}
		time.Sleep(l.look)
	}
	for i, c := range todo {
		if ok[i] {
			done = append(done, c.say)
		} else {
			silent = append(silent, c.name)
		}
	}
	return done, silent
}

// undo puts back what the list run at that time changed. A list that is not the last one left nothing to put back.
func (l *Lists) undo(at int64) error {
	o := l.load()
	if o.At != at {
		return nil
	}
	now, ok := l.states()
	if !ok {
		return errors.New("home assistant is out of reach")
	}
	silent := []string{}
	if len(o.Lights) > 0 {
		if _, there := now["scene."+before]; !there || l.ha.CallService("scene", "turn_on", []string{"scene." + before}, nil) != nil {
			silent = append(silent, "Lights")
		}
	}
	for _, c := range o.Undo {
		if err := l.ha.CallService(c.Domain, c.Service, c.Entity, c.Data); err != nil {
			if c.name == "" {
				c.name = "Ecobee"
			}
			silent = append(silent, c.name)
		} else if c.Domain == "select" || c.Entity[0] == resumeID {
			if err := l.s.SaveState(heldState, []byte(o.Held)); err != nil {
				return err
			}
		}
	}
	next := outcome{}
	if len(silent) > 0 {
		next = outcome{Name: o.Name + " undone", Silent: silent, At: l.now().UnixMilli()}
	}
	return l.save(next)
}

// Cards shows the last list: who asked, what was done, what did not answer, and Undo while the mode still stands.
func (l *Lists) Cards(time.Time) []cards.Card {
	o := l.load()
	if len(o.Silent) == 0 && (o.Name == "" || len(o.Done) == 0 && o.Empty == "") {
		return nil
	}
	name := o.Name
	if name == "" {
		name = "The house"
	}
	c := cards.Card{ID: "home:list", Kind: cards.KindMessage, Lane: cards.LaneToday, Title: name, UpdatedAt: o.At}
	lines := []string{}
	if who := mode.Who(o.By); who != "" {
		lines = append(lines, who)
	}
	if len(o.Done) > 0 {
		all := strings.Join(o.Done, ", ")
		lines = append(lines, strings.ToUpper(all[:1])+all[1:]+".")
	} else if len(o.Silent) == 0 {
		lines = append(lines, o.Empty)
	}
	if len(o.Silent) > 0 {
		lines = append(lines, strings.Join(o.Silent, ", ")+" did not answer.")
		c.Lane = cards.LaneNow
	}
	c.Body = strings.Join(lines, " ")
	if r, err := mode.Now(l.s); err == nil && r.At == o.At && r.Undoes == 0 {
		args, _ := json.Marshal(map[string]int64{"at": o.At})
		c.Actions = []cards.Action{{Label: "Undo", Kind: "mode.undo", Args: args}}
	}
	return []cards.Card{c}
}
