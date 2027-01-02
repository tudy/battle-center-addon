package live

import (
	"slices"
	"sort"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
)

const (
	passAfter = 10 * time.Second    // rule 15, and how long a line may stay without an answer before a phone is nudged too
	keepRung  = 30 * 24 * time.Hour // the same ring never rings twice in this time
)

// rung is an alert that rang, or that stood already when the hub first looked.
type rung struct {
	At int64             `json:"at"`           // epoch ms
	By map[string]string `json:"by,omitempty"` // place -> the device that took it; none: it never was to ring
}

// place is one place a waiting alert rings in.
type place struct {
	own    *owner
	since  time.Time // the owner has it since
	lined  bool      // told down its line
	nudged bool      // nudged for it, or it answered
	passed []string  // did not take it in time
}

type waiting struct {
	card   cards.Card
	places map[string]*place
}

type series struct {
	start time.Time
	sent  int
}

// desk gives each alert to one device. It does no I/O; Live locks it, feeds it and delivers what it says.
type desk struct {
	Standing map[string]int64 `json:"standing"` // card -> updatedAt of the version that first stood
	Rung     map[string]rung  `json:"rung"`

	waits  map[string]*waiting
	series map[string]*series // by device
}

// seat is a device that may ring.
type seat struct {
	holder
	Push bool // a proven push line
}

// shown is a card and the lane it shows in.
type shown struct {
	cards.Card
	Lane string
}

// told is a device to tell, by its line or by a nudge.
type told struct{ Device, How string }

func newDesk() *desk {
	return &desk{Standing: map[string]int64{}, Rung: map[string]rung{}, waits: map[string]*waiting{}, series: map[string]*series{}}
}

// look takes the cards that stand and the devices there are, and says whom to tell now. first: whatever stands is old news.
// busy asks for the next look within a second; changed says Standing or Rung did.
func (d *desk) look(now time.Time, first bool, cs []shown, ds []seat, person string) (tell []told, busy, changed bool) {
	here, wants := map[string]bool{}, map[string]bool{}
	for _, c := range cs {
		here[c.ID] = true
		if _, ok := d.Standing[c.ID]; !ok {
			if c.Card.Lane == cards.LaneLog {
				continue // it never rings there; counted from the day it is moved out
			}
			d.Standing[c.ID], changed = c.UpdatedAt, true
		}
		id := alertID(c.Card, d.Standing[c.ID])
		if first {
			d.Rung[id], changed = rung{At: now.UnixMilli()}, true
		}
		if r, ok := d.Rung[id]; ok && now.UnixMilli()-r.At > keepRung.Milliseconds()/2 { // it still stands: not forgotten
			r.At = now.UnixMilli()
			d.Rung[id], changed = r, true
		}
		if !rings(c.Card, c.Lane) {
			continue
		}
		for _, slot := range slots(c.Card) {
			r, ok := d.Rung[id]
			if _, by := r.By[slot]; ok && (by || len(r.By) == 0) {
				continue
			}
			wants[id] = true
			w := d.waits[id]
			if w == nil {
				w = &waiting{places: map[string]*place{}}
				d.waits[id] = w
			}
			w.card = c.Card
			if w.places[slot] == nil {
				w.places[slot] = &place{}
			}
		}
	}
	for id := range d.Standing {
		if !here[id] {
			delete(d.Standing, id)
			changed = true
		}
	}
	for id, r := range d.Rung {
		if now.UnixMilli()-r.At > keepRung.Milliseconds() {
			delete(d.Rung, id)
			changed = true
		}
	}
	for id := range d.waits {
		if !wants[id] {
			delete(d.waits, id)
		}
	}

	hs, seats := make([]holder, len(ds)), map[string]seat{}
	for i, s := range ds {
		hs[i], seats[s.ID] = s.holder, s
	}
	has := map[string]bool{} // devices with an alert that waits
	line := map[string]bool{}
	ids := make([]string, 0, len(d.waits))
	for id := range d.waits {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		w := d.waits[id]
		hs, person := hs, person
		if w.card.For != "" {
			hs, person = only(w.card.For, hs)
		}
		for slot, p := range w.places {
			if p.own != nil && seats[p.own.Device].As != "phone" && now.Sub(p.since) >= passAfter {
				p.passed = append(p.passed, p.own.Device)
			}
			was := p.own
			p.own = own(w.card.Alert, slot, person, hs, p.passed, now)
			if p.own == nil {
				continue
			}
			if was == nil || was.Device != p.own.Device {
				p.since, p.lined, p.nudged = now, false, false
			}
			s := seats[p.own.Device]
			has[s.ID] = true
			if s.Line && !p.lined {
				p.lined, line[s.ID] = true, true
			}
			if s.Push && !p.nudged && (!p.lined || now.Sub(p.since) >= passAfter) {
				p.nudged = true
				d.series[s.ID] = &series{start: now}
			}
			busy = busy || s.As != "phone" || s.Push && !p.nudged
		}
	}
	for _, s := range ds {
		if line[s.ID] {
			tell = append(tell, told{s.ID, "line"})
		}
		if r := d.series[s.ID]; r != nil && has[s.ID] && s.Push {
			if n := nudges(now.Sub(r.start)); n > r.sent {
				r.sent = n
				tell = append(tell, told{s.ID, "nudge"})
			}
			busy = true
		}
	}
	for id := range d.series {
		if !has[id] {
			delete(d.series, id)
		}
	}
	return tell, busy, changed
}

// answered ends the nudges of a device that asked for its alerts.
func (d *desk) answered(device string) {
	delete(d.series, device)
	for _, w := range d.waits {
		for _, p := range w.places {
			if p.own != nil && p.own.Device == device {
				p.nudged = true
			}
		}
	}
}

// ringing is an alert as GET /v1/live/alerts says it.
type ringing struct {
	ID   string     `json:"id"`
	On   []string   `json:"on"`
	Card cards.Card `json:"card"`
}

// mine is what device is to ring now.
func (d *desk) mine(device string) []ringing {
	out := []ringing{}
	for id, w := range d.waits {
		for _, p := range w.places {
			if p.own != nil && p.own.Device == device {
				out = append(out, ringing{id, p.own.On, w.card})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// take gives the alert away, once. fresh says it was given now; the same device asking again gets it again (a lost answer).
func (d *desk) take(id, device string, now time.Time) (ok, fresh bool) {
	if w := d.waits[id]; w != nil {
		for slot, p := range w.places {
			if p.own == nil || p.own.Device != device {
				continue
			}
			r := d.Rung[id]
			if r.By == nil {
				r.By = map[string]string{}
			}
			r.At, r.By[slot] = now.UnixMilli(), device
			d.Rung[id] = r
			delete(w.places, slot)
			if len(w.places) == 0 {
				delete(d.waits, id)
			}
			return true, true
		}
	}
	for _, by := range d.Rung[id].By {
		if by == device {
			return true, false
		}
	}
	return false, false
}

// kind says what a device calls itself; anything else is refused.
func kind(as string) bool {
	return slices.Contains([]string{"phone", "tablet", "pc", "browser", "tv", "watch"}, as)
}
