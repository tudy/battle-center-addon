// Package mode holds the one mode of the house: home, away, sleep, focus or gaming. It is one row in the
// "mode" change table, so the last write wins on every device.
package mode

import (
	"encoding/json"
	"fmt"

	"github.com/tudy/tuditek-hub/core/store"
)

const (
	table = "mode"
	rowID = "mode"
	// Default is the mode before anyone has set one.
	Default = "home"
)

// Modes lists the five modes in the order the Today card shows them.
var Modes = []string{"home", "away", "sleep", "focus", "gaming"}

// Row is the mode as it is stored: who set it, and what an Undo goes back to.
type Row struct {
	Mode string `json:"mode"`
	// By is the device that set it, or what the hub saw: Left, Back or Morning.
	By   string `json:"by,omitempty"`
	Prev string `json:"prev,omitempty"` // the mode before; an Undo goes back to it
	// Again: the same mode pressed once more, which runs its list again (Good night after getting up for a moment).
	Again  bool     `json:"again,omitempty"`
	Keep   []string `json:"keep,omitempty"`   // the steps of the list that stay as they are
	Undoes int64    `json:"undoes,omitempty"` // this row takes back the one set at this time
	At     int64    `json:"-"`                // epoch ms
}

// What the hub itself saw, in place of a device's name.
const (
	Left    = "left home"
	Back    = "came home"
	Morning = "morning"
)

// Who says it in words.
func Who(by string) string {
	switch by {
	case "", "hub":
		return ""
	case Left:
		return "You left home."
	case Back:
		return "You came home."
	case Morning:
		return "It is morning."
	}
	return "From " + by + "."
}

func valid(m string) bool {
	for _, x := range Modes {
		if x == m {
			return true
		}
	}
	return false
}

// Current returns the mode and when it was set (epoch milliseconds; 0 when never set).
func Current(s *store.Store) (string, int64, error) {
	r, err := Now(s)
	return r.Mode, r.At, err
}

// Now returns the whole row.
func Now(s *store.Store) (Row, error) {
	c, ok, err := s.Current(table, rowID)
	if err != nil {
		return Row{}, err
	}
	var r Row
	if ok && !c.Deleted && json.Unmarshal(c.Data, &r) == nil && valid(r.Mode) {
		r.At = c.UpdatedAt
		return r, nil
	}
	return Row{Mode: Default}, nil
}

// Set writes the mode at now (epoch milliseconds). A mode outside the five is refused. A write that would land
// in the same millisecond as the last one is nudged one millisecond later, so the store keeps it.
func Set(s *store.Store, m string, now int64, device string) error {
	return write(s, Row{Mode: m, By: device, At: now})
}

func write(s *store.Store, r Row) error {
	if !valid(r.Mode) {
		return fmt.Errorf("mode %q is not home, away, sleep, focus or gaming", r.Mode)
	}
	was, err := Now(s)
	if err != nil {
		return err
	}
	r.At = max(r.At, was.At+1)
	if r.Undoes == 0 {
		r.Prev = was.Mode
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.Add([]store.Change{{Table: table, ID: rowID, UpdatedAt: r.At, DeviceID: "hub", Data: b}})
	return err
}
