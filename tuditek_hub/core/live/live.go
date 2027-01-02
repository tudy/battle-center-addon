package live

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
	hubsync "github.com/tudy/tuditek-hub/core/sync"
)

const (
	beatEvery  = 20 * time.Second
	paceEvery  = 250 * time.Millisecond // one line says at most this often that something changed
	writeIn    = 10 * time.Second       // a device that takes longer to read one event is gone
	signInFor  = 30 * time.Minute       // a line opened with a Home Assistant sign-in lasts as long as that does
	perDevice  = 4
	linesInAll = 48
	idleEvery  = 5 * time.Second // what no write tells of: cards a module makes up as they are read, and the time of day
	stateID    = "live"
)

// Config is what the live line looks at. Home and Notify may be nil.
type Config struct {
	Store   *store.Store
	Feed    *feed.Feed
	Cards   *cards.Registry
	Devices *auth.Devices
	People  *people.Directory
	Token   string                     // the setup token
	Home    func() []byte              // what GET /v1/home says, but for its time
	Notify  func(service string) error // sends the empty nudge to a phone's push line in Home Assistant
}

// device is what the hub remembers of a device that can ring. Times are epoch ms, 0 is never.
type device struct {
	As       string `json:"as"`
	Service  string `json:"service,omitempty"`
	Proven   bool   `json:"proven,omitempty"`
	Nudged   int64  `json:"nudged,omitempty"`
	Answered int64  `json:"answered,omitempty"`
	Used     int64  `json:"used,omitempty"`
}

type saved struct {
	*desk
	Devices map[string]*device `json:"devices"`
	Started bool               `json:"started"` // it has looked once; what stood then never rings
}

// Live holds the open lines and the alerts. Make one with New, mount Routes, then Run it.
type Live struct {
	c    Config
	poke chan struct{}
	done chan struct{} // closed when Run ends

	mu      sync.Mutex
	lines   []*line // oldest first
	seq     int64
	st      saved
	savedAt time.Time
	feedNew bool // the feed is to be read again
	look    bool // something the cards may depend on was written
	home    bool // the house moved
}

type line struct {
	v    viewer
	as   string
	key  string // "" for a Home Assistant sign-in
	poke chan struct{}
	bye  chan string
	what []string
	seq  int64
}

// New makes the live line over c and starts to listen to its store.
func New(c Config) *Live {
	l := &Live{c: c, poke: make(chan struct{}, 1), done: make(chan struct{}), feedNew: true, look: true}
	l.st = saved{desk: newDesk(), Devices: map[string]*device{}}
	if kept, err := c.Store.States(stateID); err != nil {
		log.Printf("live: %v", err)
	} else if b := kept[""]; b != nil {
		if err := json.Unmarshal(b, &l.st); err != nil {
			log.Printf("live: what was kept can't be read: %v", err)
			l.st = saved{desk: newDesk(), Devices: map[string]*device{}}
		}
	}
	l.seq, _ = c.Store.Newest()
	c.Store.Watch(l.stored)
	return l
}

func (l *Live) wake() {
	select {
	case l.poke <- struct{}{}:
	default:
	}
}

// Changed says the cards a module makes up may say something new. It never blocks.
func (l *Live) Changed() {
	l.mu.Lock()
	l.look = true
	l.mu.Unlock()
	l.wake()
}

// HomeChanged says the house moved. It never blocks.
func (l *Live) HomeChanged() {
	l.mu.Lock()
	l.home = true
	l.mu.Unlock()
	l.wake()
}

// onTV are the tables the routine board of the TV is made of.
var onTV = map[string]bool{
	"runs": true, "step_runs": true, "routines": true, "steps": true, "tasks": true, "completions": true,
	"workouts": true, "sets": true, "workout_days": true, "exercises": true,
}

// named is what the line calls a stored change.
func named(c store.Change) []change {
	switch c.Table {
	case "feed", "feed_done":
		return []change{{What: "cards"}}
	case "mode":
		return []change{{What: "mode"}, {What: "cards"}}
	case "inbox_messages", "inbox_reads", "inbox_people":
		return []change{{What: "inbox"}}
	case "inbox_replies":
		return []change{{What: "replies"}, {What: "inbox"}}
	case "things", "thing_places":
		return []change{{What: "things"}}
	case "shares":
		var sh struct {
			Status string                  `json:"status"`
			To     struct{ Device string } `json:"to"`
		}
		if json.Unmarshal(c.Data, &sh) == nil && sh.Status == "sent" {
			return []change{{What: "sent", Device: sh.To.Device}}
		}
		return nil
	case "pc_queue":
		var q struct {
			Status string `json:"status"`
			SentAt int64  `json:"sentAt"`
		}
		if json.Unmarshal(c.Data, &q) == nil && q.Status == "queued" && q.SentAt == 0 {
			return []change{{What: "pending"}}
		}
		return nil
	}
	if !hubsync.ClientTable(c.Table) {
		return nil
	}
	var who struct {
		Owner  string `json:"owner"`
		Shared bool   `json:"shared"`
	}
	_ = json.Unmarshal(c.Data, &who) // no readable owner: nobody's, as in core/sync
	row := change{What: c.Table, Row: true, Owner: who.Owner, Shared: who.Shared}
	if !onTV[c.Table] {
		return []change{row}
	}
	tv := row
	tv.What = "tv"
	return []change{row, tv}
}

// stored hears of every batch the store took.
func (l *Live) stored(cs []store.Change, seq int64) {
	l.mu.Lock()
	l.seq, l.look = max(l.seq, seq), true
	for _, c := range cs {
		l.feedNew = l.feedNew || c.Table == "feed" || c.Table == "feed_done"
	}
	if len(l.lines) > 0 {
		out := []change{}
		for _, c := range cs {
			out = append(out, named(c)...)
		}
		l.tell(out)
	}
	l.mu.Unlock()
	l.wake()
}

// tell puts what changed on every line that may hear of it. Call it with mu held.
func (l *Live) tell(cs []change) {
	if len(cs) == 0 {
		return
	}
	n := len(l.c.People.List())
	for _, ln := range l.lines {
		ln.v.People = n
		got := false
		for _, w := range tells(ln.v, cs) {
			got = true
			if !slices.Contains(ln.what, w) {
				ln.what = append(ln.what, w)
			}
		}
		if got {
			ln.seq = l.seq
			select {
			case ln.poke <- struct{}{}:
			default:
			}
		}
	}
}

// Run looks after the lines and the alerts until ctx ends, and closes the lines then.
func (l *Live) Run(ctx context.Context) {
	defer close(l.done)
	t := time.NewTimer(0)
	var r reader
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.poke:
		case <-t.C:
		}
		t.Reset(l.step(time.Now(), &r))
	}
}

// reader is what Run holds between two looks.
type reader struct {
	keysAt, readAt, homeAt time.Time
	rev                    int
	live                   []cards.Card // the feed's cards, each in its own lane
	all                    []shown
	made                   [32]byte // the made-up cards, without their times
	house                  [32]byte
}

// step is one look. It returns when the next is due.
func (l *Live) step(now time.Time, r *reader) time.Duration {
	l.mu.Lock()
	open := len(l.lines) > 0
	if rev := l.c.Devices.Rev(); open && (now.Sub(r.keysAt) >= time.Second || rev != r.rev) {
		r.keysAt = now
		l.check()
	}
	open = len(l.lines) > 0
	wanted := open || len(l.st.Devices) > 0
	readCards := wanted && (l.look || l.c.Devices.Rev() != r.rev || now.Sub(r.readAt) >= idleEvery)
	readHome := open && l.c.Home != nil && (l.home || now.Sub(r.homeAt) >= idleEvery)
	next := idleEvery
	if open {
		next = time.Second
	}
	if d := paceEvery - now.Sub(r.readAt); readCards && d > 0 { // a burst of writes is one look
		readCards, next = false, min(next, d)
	}
	if d := paceEvery - now.Sub(r.homeAt); readHome && d > 0 {
		readHome, next = false, min(next, d)
	}
	feedNew := l.feedNew
	if readCards {
		l.look, l.feedNew = false, false
	}
	if readHome {
		l.home = false
	}
	l.mu.Unlock()

	out := []change{}
	if readHome {
		r.homeAt = now
		if sum := sha256.Sum256(l.c.Home()); sum != r.house {
			r.house = sum
			out = append(out, change{What: "home"})
		}
	}
	if readCards {
		r.readAt, r.rev = now, l.c.Devices.Rev()
		if l.read(r, feedNew, now) {
			out = append(out, change{What: "cards"})
		}
	}
	busy := l.alerts(now, r.all, out, r.readAt.IsZero())
	if busy {
		next = min(next, time.Second)
	}
	return next
}

// read fills r.all, and says whether the made-up cards say something new.
func (l *Live) read(r *reader, feedNew bool, now time.Time) bool {
	if feedNew || r.live == nil {
		live, err := l.c.Feed.Live()
		if err != nil {
			log.Printf("live: feed: %v", err)
			l.mu.Lock()
			l.feedNew = true // at the next look
			l.mu.Unlock()
		} else {
			r.live = live
		}
	}
	seen := map[string]bool{}
	r.all = r.all[:0]
	for _, c := range r.live {
		lane := c.Lane
		if lane == cards.LaneNow { // asked only where the mode can move it
			lane = l.c.Feed.LaneOf(c)
		}
		seen[c.ID] = true
		r.all = append(r.all, shown{c, lane})
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, c := range l.c.Cards.All(now) {
		if !seen[c.ID] {
			seen[c.ID] = true
			r.all = append(r.all, shown{c, c.Lane})
		}
		c.UpdatedAt = 0
		_ = enc.Encode(c)
	}
	sum := sha256.Sum256(b.Bytes())
	same := sum == r.made
	r.made = sum
	return !same
}

// alerts tells the lines what changed, and looks who rings.
func (l *Live) alerts(now time.Time, all []shown, out []change, unread bool) (busy bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !unread && len(l.st.Devices) > 0 {
		seats, changed := l.seats()
		who := ""
		if ps := l.c.People.List(); len(ps) > 0 {
			who = ps[0].ID // a card names nobody, so it is for the person added first
		}
		tell, more, moved := l.st.look(now, !l.st.Started, all, seats, who)
		busy, l.st.Started = more, true
		for _, t := range tell {
			if t.How == "line" {
				out = append(out, change{What: "alerts", Device: t.Device})
				continue
			}
			l.nudge(t.Device, now)
			changed = true
		}
		if changed || moved {
			l.save(now)
		}
	}
	l.tell(out)
	return busy
}

// seats are the devices that may ring. One that was removed for good is forgotten.
func (l *Live) seats() (out []seat, changed bool) {
	known := map[string]auth.Info{}
	for _, i := range l.c.Devices.List() {
		known[i.ID] = i
	}
	for id, d := range l.st.Devices {
		i, ok := known[id]
		if !ok || i.Revoked && i.UndoTill == 0 {
			delete(l.st.Devices, id)
			changed = true
			continue
		}
		if i.Revoked {
			continue
		}
		p, _ := l.c.People.ByDevice(id)
		out = append(out, seat{holder{id, d.As, p.ID, slices.ContainsFunc(l.lines, func(ln *line) bool { return ln.v.Device == id }), time.UnixMilli(d.Used)},
			l.c.Notify != nil && d.Proven && d.Service != ""})
	}
	slices.SortFunc(out, func(a, b seat) int { return strings.Compare(a.ID, b.ID) })
	return out, changed
}

// nudge wakes a device. Call it with mu held.
func (l *Live) nudge(id string, now time.Time) {
	d := l.st.Devices[id]
	if d == nil || d.Service == "" || l.c.Notify == nil {
		return
	}
	d.Nudged = now.UnixMilli()
	go func(service string) {
		if err := l.c.Notify(service); err != nil { // it is tried again by rule 10
			log.Printf("live: nudge: %v", err)
		}
	}(d.Service)
}

// save writes down what must outlive a restart. Call it with mu held.
func (l *Live) save(now time.Time) error {
	b, err := json.Marshal(l.st)
	if err == nil {
		err = l.c.Store.SaveState(stateID, b)
	}
	if err != nil {
		log.Printf("live: %v", err)
		return err
	}
	l.savedAt = now
	return nil
}

// check closes the lines whose key no longer opens the hub, or is somebody else's now. Call it with mu held.
func (l *Live) check() {
	for _, ln := range slices.Clone(l.lines) {
		if ln.key == "" {
			continue
		}
		ok := l.c.Devices.SharedTokenOn()
		if ln.v.Device != "" {
			id, live := l.c.Devices.Who(ln.key)
			p, _ := l.c.People.ByDevice(id)
			ok = live && id == ln.v.Device && p.ID == ln.v.Person
		}
		if !ok {
			l.end(ln, "key")
		}
	}
}

// end takes a line off the list and says why. Call it with mu held.
func (l *Live) end(ln *line, why string) {
	l.lines = slices.DeleteFunc(l.lines, func(x *line) bool { return x == ln })
	select {
	case ln.bye <- why:
	default:
	}
}

// open puts a line on the list; the oldest makes room (rule 8).
func (l *Live) open(ln *line) {
	l.mu.Lock()
	defer l.mu.Unlock()
	mine := []*line{}
	for _, x := range l.lines {
		if x.v.Device == ln.v.Device {
			mine = append(mine, x)
		}
	}
	if len(mine) >= perDevice {
		l.end(mine[0], "more")
	} else if len(l.lines) >= linesInAll {
		l.end(l.lines[0], "more")
	}
	l.lines = append(l.lines, ln)
	if ln.v.Device != "" && !ln.v.ReadOnly && (ln.as == "phone" || ln.as == "tablet" || ln.as == "pc") {
		if d := l.device(ln.v.Device); d.As != ln.as {
			d.As = ln.as
			l.save(time.Now())
		}
	}
	l.wake()
}

// device is the record of one device, made when there is none. Call it with mu held.
func (l *Live) device(id string) *device {
	if l.st.Devices[id] == nil {
		l.st.Devices[id] = &device{}
	}
	return l.st.Devices[id]
}

func (l *Live) close(ln *line) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = slices.DeleteFunc(l.lines, func(x *line) bool { return x == ln })
}

// serve is GET /v1/live: it writes events until the device, the hub or its key goes.
func (l *Live) serve(w http.ResponseWriter, r *http.Request) {
	ln := &line{as: r.URL.Query().Get("as"), key: auth.Bearer(r), poke: make(chan struct{}, 1), bye: make(chan string, 1)}
	if !kind(ln.as) {
		http.Error(w, "as is phone, tablet, pc, browser, tv or watch", http.StatusUnprocessableEntity)
		return
	}
	var ends <-chan time.Time
	if id, ok := l.c.Devices.Who(ln.key); ok {
		p, _ := l.c.People.ByDevice(id)
		ln.v = viewer{Device: id, Person: p.ID, ReadOnly: l.c.Devices.ReadOnly(ln.key)}
	} else {
		ln.v.Owner = true
		if !auth.IsSetup(r, l.c.Token) {
			ln.key, ends = "", time.After(signInFor)
		}
	}
	ln.v.People = len(l.c.People.List())
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	out := http.NewResponseController(w)
	send := func(event string, data any) bool {
		b, err := json.Marshal(data)
		if err != nil {
			return false
		}
		_ = out.SetWriteDeadline(time.Now().Add(writeIn)) // a writer without deadlines just waits
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		return out.Flush() == nil
	}
	l.open(ln)
	defer l.close(ln)
	seq, err := l.c.Store.Newest() // after open, so what is written in between is told
	if err != nil || !send("hello", map[string]any{"hub": l.c.Store.ID(), "seq": seq, "now": time.Now().UnixMilli()}) {
		return
	}
	beat := time.NewTicker(beatEvery)
	defer beat.Stop()
	var due <-chan time.Time
	var next time.Time // the first change goes at once; then one message each paceEvery
	for {
		say := false
		select {
		case <-r.Context().Done():
			return
		case <-l.done:
			return
		case <-ends:
			return
		case why := <-ln.bye:
			send("bye", map[string]string{"why": why})
			return
		case <-beat.C:
			if seq, err = l.c.Store.Newest(); err != nil || !send("beat", map[string]int64{"seq": seq, "now": time.Now().UnixMilli()}) {
				return
			}
		case <-due:
			due, say = nil, true
		case <-ln.poke:
			if wait := time.Until(next); wait <= 0 {
				say = true
			} else if due == nil {
				due = time.After(wait)
			}
		}
		if !say {
			continue
		}
		l.mu.Lock()
		what, seq := ln.what, ln.seq
		ln.what = nil
		l.mu.Unlock()
		if len(what) == 0 {
			continue
		}
		next = time.Now().Add(paceEvery)
		if !send("changed", map[string]any{"what": what, "seq": seq}) {
			return
		}
	}
}
