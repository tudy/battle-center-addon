package mode

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

// Register adds mode.set to the door. It is safe (a phone, tablet or the web view may set the mode). A real change
// posts one Log item; setting the mode it already has does nothing and posts nothing.
func Register(reg *actions.Registry, s *store.Store, f *feed.Feed) {
	reg.Register("mode.set", "hub", true, func(args json.RawMessage) error {
		var a struct {
			Mode string `json:"mode"`
		}
		if err := json.Unmarshal(args, &a); err != nil || !valid(a.Mode) {
			return errors.New("mode.set needs mode: home, away, sleep, focus or gaming")
		}
		prev, _, err := Current(s)
		if err != nil || prev == a.Mode {
			return err
		}
		now := time.Now().UnixMilli()
		if err := Set(s, a.Mode, now, "hub"); err != nil {
			return err
		}
		return f.Post(cards.Card{
			ID: fmt.Sprintf("mode:%d", now), Kind: cards.KindMessage, Lane: cards.LaneLog,
			Title: "Mode set to " + labels[a.Mode],
		})
	})
}
