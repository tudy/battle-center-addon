// Package live is the hub speaking first (contract/live, parts 1 to 3): one line that says "tasks changed, 812" to every open
// device, an empty nudge that wakes a closed phone, and one owner for each alert, so one device rings and not all of them.
package live

import (
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/people"
)

// viewer is who holds a line.
type viewer struct {
	Owner, ReadOnly bool
	Person          string // "" is the house
	People          int    // how many the home has
	Device          string
}

// change is something that changed, as far as the line names it.
type change struct {
	What   string
	Device string // alerts, sent: whose
	Row    bool   // it is somebody's row: Owner and Shared count
	Owner  string
	Shared bool
}

// readOnly is what a read-only display hears of.
var readOnly = map[string]bool{"routines": true, "steps": true, "schedules": true, "routine_starts": true, "runs": true, "tv": true}

// hears says whether v may know of c. It is never wider than the call the line points to.
func (v viewer) hears(c change) bool {
	house := !v.Owner && !v.ReadOnly && v.Person == ""
	switch {
	case v.ReadOnly:
		return readOnly[c.What]
	case c.What == "alerts" || c.What == "sent":
		return c.Device == v.Device
	case c.What == "inbox" || c.What == "replies" || c.What == "things":
		return !house || v.People == 0
	case v.Person == "" || !c.Row:
		return true
	}
	return c.Shared || c.Owner == v.Person || v.People == 1 && people.Unowned(c.Owner)
}

// tells is rule 1.
func tells(v viewer, changed []change) []string {
	out := []string{}
	for _, c := range changed {
		if v.hears(c) && !slices.Contains(out, c.What) {
			out = append(out, c.What)
		}
	}
	return out
}

// nudges is rule 10: how many nudges are due this long after the first.
func nudges(since time.Duration) int {
	n := 0
	for at := time.Duration(0); n < 10 && at <= since; n++ {
		if early := []time.Duration{10, 30, 120, 600}; n < len(early) {
			at = early[n] * time.Second
		} else {
			at += 1800 * time.Second
		}
	}
	return n
}

// services are the only Home Assistant services the nudge may call: the apps' own push lines.
var services = regexp.MustCompile(`^mobile_app_[a-z0-9_]{1,64}$`)

// alertID names an alert: the card and what makes it ring, or the version of the card that first stood.
func alertID(c cards.Card, standing int64) string {
	if c.Ring != "" {
		return c.ID + "#" + c.Ring
	}
	return fmt.Sprintf("%s@%d", c.ID, standing)
}

// rings is rule 13 but for what has rung already. lane is where the card shows.
func rings(c cards.Card, lane string) bool {
	if c.Alert != nil && len(c.Alert) == 0 || lane != c.Lane {
		return false
	}
	return c.Lane == cards.LaneNow || c.Lane == cards.LaneToday && len(c.Alert) > 0
}

// inUse is how long after the last touch a person is still taken to be at a device.
const inUse = 2 * time.Minute

// holder is a device as owners sees it.
type holder struct {
	ID, As, Person string
	Line           bool
	Used           time.Time
}

// owner is who rings an alert, and where: on the device itself, or on the watch behind it.
type owner struct {
	Device string
	On     []string
}

// The two places an alert can ring. An alert that names no device has one.
const (
	first  = "phone" // the phone with its watch, or the one device the hub picks
	tablet = "tablet"
)

// slots are the places c rings in.
func slots(c cards.Card) []string {
	out := []string{}
	if c.Alert == nil || slices.Contains(c.Alert, "phone") || slices.Contains(c.Alert, "watch") {
		out = append(out, first)
	}
	if slices.Contains(c.Alert, "tablet") {
		out = append(out, tablet)
	}
	return out
}

// newest is the one of ds that fits and was used last.
func newest(ds []holder, fits func(holder) bool) *holder {
	var got *holder
	for i, d := range ds {
		if fits(d) && (got == nil || d.Used.After(got.Used)) {
			got = &ds[i]
		}
	}
	return got
}

// only is who may ring what was sent to one device: that device alone, whoever's it is (rule 14).
func only(device string, hs []holder) ([]holder, string) {
	for _, h := range hs {
		if h.ID == device {
			return []holder{h}, h.Person
		}
	}
	return nil, ""
}

// own is rule 14 for one place: who rings alert (a card's list) of person there, or nil for nobody yet. passed are the
// devices that did not take it in time (rule 15).
func own(alert []string, slot, person string, ds []holder, passed []string, now time.Time) *owner {
	mine := func(d holder) bool { return d.Person == person && !slices.Contains(passed, d.ID) }
	if slot == tablet {
		if d := newest(ds, func(d holder) bool {
			return d.As == "tablet" && (d.Person == "" || d.Person == person) && !slices.Contains(passed, d.ID)
		}); d != nil {
			return &owner{d.ID, []string{"tablet"}}
		}
		if len(passed) == 0 || slices.Contains(alert, "phone") || slices.Contains(alert, "watch") {
			return nil // no tablet yet, or the phone rings as it is
		}
	}
	if alert == nil {
		if d := newest(ds, func(d holder) bool {
			return mine(d) && d.Line && (d.As == "pc" || d.As == "phone") && now.Sub(d.Used) < inUse
		}); d != nil {
			return &owner{d.ID, []string{d.As}}
		}
	}
	d := newest(ds, func(d holder) bool { return d.Person == person && d.As == "phone" })
	if d == nil {
		return nil
	}
	on := []string{}
	for _, k := range alert {
		if k == "phone" || k == "watch" {
			on = append(on, k)
		}
	}
	if len(on) == 0 {
		on = []string{"phone"}
	}
	return &owner{d.ID, on}
}
