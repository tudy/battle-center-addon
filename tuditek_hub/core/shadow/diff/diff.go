// Package diff is the shadow hub's release card: the alerts the candidate rules would show and the live rules would
// not (or the reverse), on the house events of the day. The rules come in as functions, so core does not import a
// module. shortcut: cmd/hub passes the same house rules to both sides until a release keeps the previous rules, so the
// card stays empty until then; upgrade when Preview ships a candidate.
package diff

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
)

// CardID is the release card's id in the shadow feed.
const CardID = "shadow:diff"

// Rules returns the ids of the alerts that show for these entities at local time "HH:MM".
type Rules func(entities []mirror.Entity, local string) []string

// Source is the house: the Home Assistant mirror, or a fake in a test.
type Source interface {
	Entities() ([]mirror.Entity, bool, int64)
	TimeZone() *time.Location
	Subscribe(func(mirror.Line))
}

// Poster is where the release card goes: the shadow feed, or a fake in a test.
type Poster interface {
	Post(cards.Card) error
	Clear(id string) error
}

// Difference is an alert the two rule sets disagreed on. Live and Candidate are what they showed the last time they
// disagreed, and Last is when (epoch ms).
type Difference struct {
	ID        string `json:"id"`
	Live      bool   `json:"live"`
	Candidate bool   `json:"candidate"`
	Last      int64  `json:"last"`
}

// Log keeps the last disagreement of each alert id. It is in memory: a restart starts the day again.
type Log struct {
	mu    sync.Mutex
	diffs map[string]Difference
}

// NewLog makes an empty log.
func NewLog() *Log { return &Log{diffs: map[string]Difference{}} }

// Record compares one event's alerts and keeps each id the two sides disagree on.
func (l *Log) Record(at int64, live, candidate []string) {
	lv, cv := set(live), set(candidate)
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range append(append([]string{}, live...), candidate...) {
		if a, b := lv[id], cv[id]; a != b {
			l.diffs[id] = Difference{ID: id, Live: a, Candidate: b, Last: at}
		}
	}
}

// Since lists the differences last seen at or after start (epoch ms), sorted by id.
func (l *Log) Since(start int64) []Difference {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Difference{}
	for _, d := range l.diffs {
		if d.Last >= start {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Routes serves GET /v1/shadow/diff: {"differences": [...]} for today's local day (tz gives the hub's time zone).
func Routes(mux *http.ServeMux, l *Log, tz func() *time.Location) {
	mux.HandleFunc("GET /v1/shadow/diff", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"differences": l.Since(dayStart(time.Now().UnixMilli(), tz()))})
	})
}

// Watcher runs both rule sets on every mirror line and keeps the release card in step with the log.
type Watcher struct {
	src             Source
	live, candidate Rules
	log             *Log
	poster          Poster
	mu              sync.Mutex // mirror lines can arrive from two goroutines
	last            string     // what the card last showed, so an unchanged day posts nothing
}

// Watch starts the comparison on src: each line runs live and candidate, and the card is posted while any alert
// differs today and cleared when none does.
func Watch(src Source, live, candidate Rules, l *Log, p Poster) *Watcher {
	w := &Watcher{src: src, live: live, candidate: candidate, log: l, poster: p}
	src.Subscribe(w.line)
	return w
}

func (w *Watcher) line(l mirror.Line) {
	ents, _, _ := w.src.Entities()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.log.Record(l.T, w.live(ents, l.Local), w.candidate(ents, l.Local))
	ds := w.log.Since(dayStart(l.T, w.src.TimeZone()))
	key := summary(ds)
	if key == w.last {
		return
	}
	w.last = key
	if len(ds) == 0 {
		if err := w.poster.Clear(CardID); err != nil {
			log.Printf("shadow diff: clear: %v", err)
		}
		return
	}
	if err := w.poster.Post(Card(ds, l.T)); err != nil {
		log.Printf("shadow diff: post: %v", err)
	}
}

// Card is the release card: one message in Today, one row per alert that differs.
func Card(ds []Difference, now int64) cards.Card {
	items := make([]cards.Item, 0, len(ds))
	for _, d := range ds {
		who := "Live rules would show it"
		if d.Candidate {
			who = "New rules would show it"
		}
		items = append(items, cards.Item{Label: d.ID, Value: who})
	}
	return cards.Card{
		ID:        CardID,
		Kind:      cards.KindMessage,
		Lane:      cards.LaneToday,
		Title:     fmt.Sprintf("%d difference(s) from live today", len(ds)),
		Body:      "Review the difference before you say go.",
		Items:     items,
		UpdatedAt: now,
	}
}

// summary is what the card shows: the ids and which side shows each. The time is left out, so a repeat posts nothing.
func summary(ds []Difference) string {
	var b strings.Builder
	for _, d := range ds {
		fmt.Fprintf(&b, "%s:%t:%t;", d.ID, d.Live, d.Candidate)
	}
	return b.String()
}

func set(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// dayStart is the epoch ms of local midnight of the day holding t.
func dayStart(t int64, loc *time.Location) int64 {
	y, m, d := time.UnixMilli(t).In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc).UnixMilli()
}
