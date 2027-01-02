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

// keepState remembers what Good night leaves alone, as the last device that named it did, for the devices that do not.
const keepState = "mode:keep"

// Register adds mode.set and mode.undo to the door. Both are safe (a phone, tablet or the web view may set the mode).
// A real change posts one Log item; setting the mode it already has does nothing and posts nothing, unless it says again.
func Register(reg *actions.Registry, s *store.Store, f *feed.Feed) {
	set := func(r Row, title string) error {
		now := time.Now().UnixMilli()
		r.At = now
		if err := write(s, r); err != nil {
			return err
		}
		return f.Post(cards.Card{
			ID: fmt.Sprintf("mode:%d", now), Kind: cards.KindMessage, Lane: cards.LaneLog, Title: title, Body: Who(r.By),
		})
	}
	reg.RegisterBy("mode.set", "hub", true, func(args json.RawMessage, device string) error {
		var a struct {
			Mode  string    `json:"mode"`
			Again bool      `json:"again"`
			Keep  *[]string `json:"keep"`
		}
		if err := json.Unmarshal(args, &a); err != nil || !valid(a.Mode) {
			return errors.New("mode.set needs mode: home, away, sleep, focus or gaming")
		}
		was, err := Now(s)
		if err != nil || was.Mode == a.Mode && !a.Again {
			return err
		}
		r := Row{Mode: a.Mode, By: device, Again: a.Again}
		if a.Mode == "sleep" {
			if r.Keep, err = keep(s, a.Keep); err != nil {
				return err
			}
		}
		return set(r, "Mode set to "+labels[a.Mode])
	})
	reg.RegisterBy("mode.undo", "hub", true, func(args json.RawMessage, device string) error {
		var a struct {
			At int64 `json:"at"` // the change meant; 0 = the last one
		}
		if err := json.Unmarshal(args, &a); len(args) > 0 && err != nil {
			return errors.New("mode.undo takes at, the time the mode was set")
		}
		was, err := Now(s)
		if err != nil {
			return err
		}
		if was.Prev == "" || was.Undoes != 0 || a.At != 0 && a.At != was.At {
			return errors.New("the mode has changed since, so there is nothing to undo")
		}
		return set(Row{Mode: was.Prev, By: device, Undoes: was.At}, labels[was.Mode]+" undone, back to "+labels[was.Prev])
	})
}

// keep saves the list a device names and returns it, or the last one saved.
func keep(s *store.Store, named *[]string) ([]string, error) {
	if named != nil {
		if len(*named) > 20 {
			return nil, errors.New("keep names too many steps")
		}
		b, err := json.Marshal(*named)
		if err != nil {
			return nil, err
		}
		return *named, s.SaveState(keepState, b)
	}
	all, err := s.States(keepState)
	if err != nil || all[""] == nil {
		return nil, err
	}
	var out []string
	return out, json.Unmarshal(all[""], &out)
}
