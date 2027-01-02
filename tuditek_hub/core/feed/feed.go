// Package feed keeps the three lanes (Now, Today, Log). Modules post and clear items; a device that deals with an
// item writes a feed_done change, which clears it on every device. Everything is kept in the store, so it syncs.
package feed

import (
	"encoding/json"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/store"
)

const (
	itemTable = "feed"      // one change per post or clear; the newest wins
	doneTable = "feed_done" // written when an item is dealt with; holds the item version it dealt with
	hubDevice = "hub"
	logCap    = 200 // the Log shows the newest 200
)

type Feed struct {
	s   *store.Store
	reg *cards.Registry
	now func() time.Time

	mu    sync.Mutex
	last  int64                   // the newest stamp the hub wrote
	route func(cards.Card) string // set by SetRoute; nil means every card keeps its lane
}

func New(s *store.Store, reg *cards.Registry) *Feed {
	return &Feed{s: s, reg: reg, now: time.Now}
}

// stamp gives each hub write its own millisecond, so two writes in one ms never clash and the newest always wins.
// The hub stamps every write, so a device clock cannot hide or reorder a hub post.
func (f *Feed) stamp() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.now().UnixMilli()
	if t <= f.last {
		t = f.last + 1
	}
	f.last = t
	return t
}

// Post puts a card in its lane. The hub stamps it; a module's updatedAt is replaced.
func (f *Feed) Post(c cards.Card) error {
	if err := c.Check(); err != nil {
		return err
	}
	c.UpdatedAt = f.stamp()
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = f.s.Add([]store.Change{{Table: itemTable, ID: c.ID, UpdatedAt: c.UpdatedAt, DeviceID: hubDevice, Data: data}})
	return err
}

// Clear removes an item from every lane.
func (f *Feed) Clear(id string) error {
	_, err := f.s.Add([]store.Change{{Table: itemTable, ID: id, UpdatedAt: f.stamp(), DeviceID: hubDevice, Deleted: true}})
	return err
}

// Done clears an item everywhere. It records the item version it dealt with, not a time, so a device clock
// cannot hide a later post. A later post (a newer version) shows again.
func (f *Feed) Done(id string) error {
	version := int64(0)
	rows, err := f.s.Latest(itemTable)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.ID == id {
			version = r.UpdatedAt
		}
	}
	data, err := json.Marshal(map[string]int64{"version": version})
	if err != nil {
		return err
	}
	_, err = f.s.Add([]store.Change{{Table: doneTable, ID: id, UpdatedAt: f.stamp(), DeviceID: hubDevice, Data: data}})
	return err
}

// Snapshot is what GET /v1/feed returns, each lane newest first.
type Snapshot struct {
	Now   []cards.Card `json:"now"`
	Today []cards.Card `json:"today"`
	Log   []cards.Card `json:"log"`
}

// Live returns the cards that stand, newest first, each in the lane it was posted in (LaneOf says where it shows).
func (f *Feed) Live() ([]cards.Card, error) {
	dones := map[string]int64{} // item id -> the newest version dealt with
	drows, err := f.s.Latest(doneTable)
	if err != nil {
		return nil, err
	}
	for _, d := range drows {
		var v struct {
			Version int64 `json:"version"`
		}
		if !d.Deleted && json.Unmarshal(d.Data, &v) == nil {
			dones[d.ID] = v.Version
		}
	}
	rows, err := f.s.Latest(itemTable)
	if err != nil {
		return nil, err
	}
	var live []cards.Card
	for _, r := range rows {
		if r.Deleted {
			continue
		}
		if dv, ok := dones[r.ID]; ok && dv >= r.UpdatedAt {
			continue
		}
		var c cards.Card
		if err := json.Unmarshal(r.Data, &c); err != nil {
			continue // a bad row is skipped, not allowed to blank the feed
		}
		c.ID, c.UpdatedAt = r.ID, r.UpdatedAt                // the row decides identity and time, as Done does
		c.Untrusted = c.Untrusted || r.DeviceID != hubDevice // a device's text, or a hub card that says so, is outside text
		if c.Check() != nil {
			continue
		}
		live = append(live, c)
	}
	sort.SliceStable(live, func(i, j int) bool { return live[i].UpdatedAt > live[j].UpdatedAt })
	return live, nil
}

func (f *Feed) Snapshot() (Snapshot, error) {
	live, err := f.Live()
	if err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{Now: []cards.Card{}, Today: []cards.Card{}, Log: []cards.Card{}}
	for _, c := range live {
		c.Lane = f.LaneOf(c)
		switch c.Lane {
		case cards.LaneNow:
			snap.Now = append(snap.Now, c)
		case cards.LaneToday:
			snap.Today = append(snap.Today, c)
		case cards.LaneLog:
			if len(snap.Log) < logCap {
				snap.Log = append(snap.Log, c)
			}
		}
	}
	return snap, nil
}

// Routes serves GET /v1/feed, POST /v1/feed/{id}/done and GET /v1/cards. Register them on the mux that sync.Routes
// guards, so the Bearer token covers them.
func Routes(mux *http.ServeMux, f *Feed) {
	mux.HandleFunc("GET /v1/feed", func(w http.ResponseWriter, r *http.Request) {
		snap, err := f.Snapshot()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(snap)
	})
	mux.HandleFunc("POST /v1/feed/{id}/done", func(w http.ResponseWriter, r *http.Request) {
		if err := f.Done(r.PathValue("id")); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /v1/cards", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(f.reg.All(f.now()))
	})
}
