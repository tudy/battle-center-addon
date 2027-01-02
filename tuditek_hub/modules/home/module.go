package home

import (
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
)

// Source is the live house: the Home Assistant mirror (core/ha/mirror) or a fake in a test.
type Source interface {
	Entities() ([]mirror.Entity, bool, int64)
	TimeZone() *time.Location
	Subscribe(func(mirror.Line))
}

// Poster is where alerts go: the feed (core/feed) or a fake in a test.
type Poster interface {
	Post(cards.Card) error
	Clear(id string) error
}

// Watcher runs the house rules on every mirror line and posts or clears the alerts (rules 2 to 4).
type Watcher struct {
	poster Poster
	mu     sync.Mutex // mirror lines can arrive from two goroutines (events and the minute tick)
	state  map[string]*int64
}

// Watch starts the house rules on src: each line of the house recording runs them and posts to p.
func Watch(src Source, p Poster) *Watcher {
	w := &Watcher{poster: p, state: map[string]*int64{}}
	src.Subscribe(func(l mirror.Line) {
		ents, _, _ := src.Entities()
		w.line(ents, l)
	})
	return w
}

func (w *Watcher) line(ents []mirror.Entity, l mirror.Line) {
	w.mu.Lock()
	defer w.mu.Unlock()
	items := HouseRules(TakeSnapshot(ents), l.Local)
	byID := make(map[string]Item, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	r := Settle(w.state, itemIDs(items), l.T)
	w.state = r.State
	for _, id := range r.Post {
		if err := w.poster.Post(ToCard(byID[id])); err != nil {
			log.Printf("home: post %s: %v", id, err)
		}
	}
	for _, id := range r.Clear {
		if err := w.poster.Clear("home:" + id); err != nil {
			log.Printf("home: clear %s: %v", id, err)
		}
	}
}

// said is the body of GET /v1/home.
type said struct {
	At    int64 `json:"at"`
	Stale bool  `json:"stale"`
	Snapshot
	Alerts []Item `json:"alerts"`
}

func say(src Source) said {
	ents, stale, at := src.Entities()
	snap := TakeSnapshot(ents)
	return said{at, stale, snap, HouseRules(snap, time.Now().In(src.TimeZone()).Format("15:04"))}
}

// Said is what GET /v1/home answers but for its time, so the live line can tell whether a page would look different.
func Said(src Source) []byte {
	s := say(src)
	s.At = 0
	b, _ := json.Marshal(s)
	return b
}

// Routes serves GET /v1/home: {at, stale, ...snapshot, alerts}. Register it on the mux that sync.Routes guards.
func Routes(mux *http.ServeMux, src Source) {
	mux.HandleFunc("GET /v1/home", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(say(src))
	})
}
