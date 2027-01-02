package home

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/mode"
)

// Leaving home and coming back (contract/modes, rule 6). The phone says where its person is and the sensors whether
// somebody moves at home; they only report. This decides, and sets the mode through the door like any device.

const (
	awayFor       = 10 * 60_000 // ms out of the house before Away
	settle        = 2 * 60_000  // the door and the stairs still move the sensors this long
	quietFor      = 30 * 60_000 // ms without a move when somebody seems to have stayed
	presenceState = "home:presence"
)

type seen struct {
	Off  bool   `json:"off"`  // switched off by a person
	At   string `json:"at"`   // "home" or "away", as settled; "" = not known yet
	Gone int64  `json:"gone"` // out since (epoch ms), not settled yet; 0 = not out
	Move int64  `json:"move"` // the last move a sensor saw since then
}

// Presence watches the house for it.
type Presence struct {
	house Source
	door  *actions.Door
	s     *store.Store
	mu    sync.Mutex
	st    seen
}

// WatchPresence starts it. The first look and a restart change nothing by themselves.
func WatchPresence(house Source, door *actions.Door, s *store.Store) *Presence {
	p := &Presence{house: house, door: door, s: s}
	if all, err := s.States(presenceState); err == nil && all[""] != nil {
		json.Unmarshal(all[""], &p.st)
	}
	house.Subscribe(p.line)
	return p
}

// where is "home" when anybody is, "away" when everybody is known to be out, "unknown" when a phone does not say, "" without a person.
func where(ents []mirror.Entity) string {
	out := ""
	for _, e := range ents {
		switch {
		case !strings.HasPrefix(e.EntityID, "person."):
		case e.State == "home":
			return "home"
		case away(e.State):
			out = "unknown"
		case out == "":
			out = "away"
		}
	}
	return out
}

func moves(e mirror.Entity) bool {
	c, _ := e.Attributes["device_class"].(string)
	return strings.HasPrefix(e.EntityID, "binary_sensor.") && e.State == "on" && (c == "occupancy" || c == "motion" || c == "presence")
}

func cleans(ents []mirror.Entity) bool {
	for _, e := range ents {
		if strings.HasPrefix(e.EntityID, "vacuum.") && e.State != "docked" && !away(e.State) {
			return true
		}
	}
	return false
}

// next is the rule: what is known after this line, and whether the person just left or came back.
func next(st seen, at string, moved bool, t int64) (seen, string) {
	switch at {
	case "home":
		was := st.At
		st.At, st.Gone, st.Move = "home", 0, 0
		if was == "away" {
			return st, mode.Back
		}
	case "away":
		switch {
		case st.At != "home":
			st.At = "away"
		case st.Gone == 0:
			st.Gone = t
		default:
			if moved && t-st.Gone > settle {
				st.Move = t
			}
			if t-st.Gone >= awayFor && (st.Move == 0 || t-st.Move >= quietFor) {
				st.At, st.Gone, st.Move = "away", 0, 0
				return st, mode.Left
			}
		}
	default: // nobody can tell: start counting again when the phone is back
		st.Gone, st.Move = 0, 0
	}
	return st, ""
}

func (p *Presence) line(l mirror.Line) {
	if l.Type == "state" && !strings.HasPrefix(l.EntityID, "person.") && !strings.HasPrefix(l.EntityID, "binary_sensor.") {
		return
	}
	ents, stale, _ := p.house.Entities()
	if stale {
		return
	}
	moved := l.Type == "state" && l.State != nil && moves(mirror.Entity{EntityID: l.EntityID, State: *l.State, Attributes: l.Attributes}) && !cleans(ents)
	p.mu.Lock()
	defer p.mu.Unlock()
	now, event := next(p.st, where(ents), moved, l.T)
	if now != p.st {
		p.st = now
		if err := p.save(); err != nil {
			log.Printf("home: presence: %v", err)
		}
	}
	if event == "" || p.st.Off {
		return
	}
	m, _, err := mode.Current(p.s)
	if err != nil {
		log.Printf("home: presence: %v", err)
		return
	}
	to := "away"
	if event == mode.Back {
		if to = "home"; m != "away" {
			return
		}
	}
	args, _ := json.Marshal(map[string]string{"mode": to})
	go func() { // never hold up the house's line for the door
		if status, detail, err := p.door.Run(fmt.Sprintf("presence:%s:%d", to, l.T), "mode.set", args, l.T, event); err != nil || status != "done" {
			log.Printf("home: presence: %s %s %v", status, detail, err)
		}
	}()
}

func (p *Presence) save() error {
	b, err := json.Marshal(p.st)
	if err != nil {
		return err
	}
	return p.s.SaveState(presenceState, b)
}

// Register adds home.presence {on}: the switch of the rule.
func (p *Presence) Register(reg *actions.Registry) {
	reg.Register("home.presence", "hub", true, func(raw json.RawMessage) error {
		var a struct {
			On *bool `json:"on"`
		}
		if err := json.Unmarshal(raw, &a); err != nil || a.On == nil {
			return fmt.Errorf("on (true or false) is required")
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		p.st.Off = !*a.On
		return p.save()
	})
}

// Routes serves GET /v1/home/presence: {on, at, say}. say is why the rule cannot run, or "".
func (p *Presence) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/home/presence", func(w http.ResponseWriter, r *http.Request) {
		ents, stale, _ := p.house.Entities()
		at, say := where(ents), ""
		switch {
		case stale:
			say = "Home Assistant is out of reach"
		case at == "":
			say = "No phone says where you are"
		case at == "unknown":
			say = "Needs phone location"
		}
		p.mu.Lock()
		on := !p.st.Off
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"on": on, "at": at, "say": say})
	})
}
