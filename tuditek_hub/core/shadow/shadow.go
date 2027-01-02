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
	top, err := c.live.Newest()
	if err != nil {
		return 0, err
	}
	n := 0
	for {
		cs, at, err := c.live.Page(c.seq, top, store.PageSize)
		if err != nil || len(cs) == 0 {
			return n, err
		}
		cs = slices.DeleteFunc(cs, func(c store.Change) bool { return sync.LiveOnly(c.Table) })
		if _, err := c.shadow.Add(cs); err != nil {
			return n, err
		}
		c.seq, n = at, n+len(cs)
	}
}
