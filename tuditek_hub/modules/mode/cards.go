package mode

import (
	"encoding/json"
	"log"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/store"
)

var labels = map[string]string{"home": "Home", "away": "Away", "sleep": "Sleep", "focus": "Focus", "gaming": "Gaming"}

// Source is the card source for the Today lane: one control card showing the mode, with a button per mode.
// A read error logs and shows no card, so one bad module cannot blank the screens.
func Source(s *store.Store) cards.Source {
	return func(now time.Time) []cards.Card {
		m, at, err := Current(s)
		if err != nil {
			log.Printf("mode: read: %v", err)
			return nil
		}
		acts := make([]cards.Action, 0, len(Modes))
		for _, x := range Modes {
			args, _ := json.Marshal(map[string]string{"mode": x})
			acts = append(acts, cards.Action{Label: labels[x], Kind: "mode.set", Args: args})
		}
		return []cards.Card{{
			ID: rowID, Kind: cards.KindControl, Lane: cards.LaneToday, Title: "Mode",
			Items:     []cards.Item{{Label: "Now", Value: labels[m]}},
			Actions:   acts,
			UpdatedAt: at,
		}}
	}
}
