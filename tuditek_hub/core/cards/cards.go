// Package cards holds the four card shapes the apps draw (list, control, message, chart) and the registry where
// modules add their card sources. Apps never see a module, only these cards.
package cards

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

const (
	KindList    = "list"
	KindControl = "control"
	KindMessage = "message"
	KindChart   = "chart"
)

const (
	LaneNow   = "now"   // needs the owner; the only lane allowed to notify
	LaneToday = "today" // worth knowing
	LaneLog   = "log"   // the rest, searchable
)

type Item struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Action is a button on a card. Kind names a registered action; Args go to it as they are.
type Action struct {
	Label string          `json:"label"`
	Kind  string          `json:"kind"`
	Args  json.RawMessage `json:"args"`
}

type Card struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Lane      string   `json:"lane"`
	Title     string   `json:"title"`
	Source    string   `json:"source,omitempty"` // where the card comes from ("Laundry"); the apps show it after the lane
	Body      string   `json:"body"`
	Items     []Item   `json:"items"`
	Actions   []Action `json:"actions"`
	UpdatedAt int64    `json:"updatedAt"`
	Untrusted bool     `json:"untrusted"` // text written from outside the hub; the apps show it as such
	// Alert names the devices that ring: "phone", "tablet", "watch". Nil: the hub picks one (contract/live part 3). Empty: none does.
	Alert []string `json:"alert,omitzero"`
	// Ring is what makes a standing card ring again: a new value rings, the same one never rings twice.
	Ring string `json:"ring,omitempty"`
	// For is the id of the one device that may ring it, "" for the rule above. The hub's own: no app sees it.
	For string `json:"-"`
}

// Check fills empty lists with [] (apps expect arrays, not null) and refuses a card the apps cannot show.
func (c *Card) Check() error {
	if c.ID == "" {
		return fmt.Errorf("card needs an id")
	}
	switch c.Kind {
	case KindList, KindControl, KindMessage, KindChart:
	default:
		return fmt.Errorf("card %q: kind %q is not list, control, message or chart", c.ID, c.Kind)
	}
	switch c.Lane {
	case LaneNow, LaneToday, LaneLog:
	default:
		return fmt.Errorf("card %q: lane %q is not now, today or log", c.ID, c.Lane)
	}
	if c.Items == nil {
		c.Items = []Item{}
	}
	if c.Actions == nil {
		c.Actions = []Action{}
	}
	return nil
}

// Source returns a module's cards for the moment now.
type Source func(now time.Time) []Card

type Registry struct{ sources []Source }

func NewRegistry() *Registry { return &Registry{} }

// Register adds a module's card source. Modules register at start-up.
func (r *Registry) Register(src Source) { r.sources = append(r.sources, src) }

// All returns every card of every source, newest first. A card that fails Check is left out, so one bad module
// cannot blank the screens.
func (r *Registry) All(now time.Time) []Card {
	out := []Card{}
	for _, src := range r.sources {
		for _, c := range src(now) {
			if c.Check() == nil {
				out = append(out, c)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out
}
