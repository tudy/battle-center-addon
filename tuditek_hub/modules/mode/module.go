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

type data struct {
	Mode string `json:"mode"`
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
	rows, err := s.Latest(table)
	if err != nil {
		return "", 0, err
	}
	for _, r := range rows {
		var d data
		if r.ID == rowID && !r.Deleted && json.Unmarshal(r.Data, &d) == nil && valid(d.Mode) {
			return d.Mode, r.UpdatedAt, nil
		}
	}
	return Default, 0, nil
}

// Set writes the mode at now (epoch milliseconds). A mode outside the five is refused. A write that would land
// in the same millisecond as the last one is nudged one millisecond later, so the store keeps it.
func Set(s *store.Store, m string, now int64, device string) error {
	if !valid(m) {
		return fmt.Errorf("mode %q is not home, away, sleep, focus or gaming", m)
	}
	_, prev, err := Current(s)
	if err != nil {
		return err
	}
	if now <= prev {
		now = prev + 1
	}
	b, err := json.Marshal(data{Mode: m})
	if err != nil {
		return err
	}
	_, err = s.Add([]store.Change{{Table: table, ID: rowID, UpdatedAt: now, DeviceID: device, Data: b}})
	return err
}
