package feed

import "github.com/tudy/tuditek-hub/core/cards"

// SetRoute sets where a Now card shows when the feed is read: fn returns its lane. Nothing is written, so a
// change of route (a new mode) moves cards at once and moves them back when it ends.
func (f *Feed) SetRoute(fn func(cards.Card) string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.route = fn
}

// laneOf is the lane a card shows in. Only a Now card can be moved by the route.
func (f *Feed) laneOf(c cards.Card) string {
	f.mu.Lock()
	fn := f.route
	f.mu.Unlock()
	if fn == nil || c.Lane != cards.LaneNow {
		return c.Lane
	}
	return fn(c)
}
