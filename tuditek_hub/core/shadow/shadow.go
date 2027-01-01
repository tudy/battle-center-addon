// Package shadow is the Preview hub's copy of the data. Refresh copies the live store's changes into a second
// store; the shadow's actions (actions.Registry.Shadow) are logged as "would have run" and never reach the house.
package shadow

import (
	"slices"

	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
)

// Copy follows the live store. seq is the live seq copied so far; a fresh Copy starts at 0 and the store
// ignores changes it already holds, so a restart copies everything again safely.
type Copy struct {
	live, shadow *store.Store
	seq          int64
}

// New makes a copy from live into shadow. Call Refresh to copy.
func New(live, shadow *store.Store) *Copy { return &Copy{live: live, shadow: shadow} }

// Refresh copies every live change newer than the last refresh and returns how many it copied.
// The daily sweep calls it; the hub calls it once at start.
func (c *Copy) Refresh() (int, error) {
	cs, max, err := c.live.Since(c.seq)
	if err != nil {
		return 0, err
	}
	cs = slices.DeleteFunc(cs, func(c store.Change) bool { return sync.LiveOnly(c.Table) })
	if len(cs) > 0 {
		if _, err := c.shadow.Add(cs); err != nil {
			return 0, err
		}
	}
	c.seq = max
	return len(cs), nil
}
