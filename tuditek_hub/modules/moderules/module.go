// Package moderules makes the five modes do things. When a mode is set, its actions run once (through the door).
// The Now lane follows the mode: a Now card the mode does not keep shows in Today. GET /v1/mode/rules gives the
// phone's loudness and whether PC builds run. The data is contract/modes/modes.json, copied here (the test checks it).
package moderules

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/mode"
)

//go:embed modes.json
var modesJSON []byte

type action struct {
	Kind string          `json:"kind"`
	Args json.RawMessage `json:"args"`
}

type entry struct {
	Label   string   `json:"label"`
	Actions []action `json:"actions"`
	Now     []string `json:"now"`
	Volume  string   `json:"volume"`
	PCBuild string   `json:"pcBuild"`
	Until   string   `json:"until"` // HH:MM; the mode ends by itself at this hour
}

var modes = func() map[string]entry {
	var f struct {
		Modes map[string]entry `json:"modes"`
	}
	if err := json.Unmarshal(modesJSON, &f); err != nil {
		panic("moderules: modes.json does not parse: " + err.Error())
	}
	return f.Modes
}()

// route is rule 1: a Now card whose id matches no prefix of the mode's now list shows in Today; any other card keeps its lane.
func route(lane, id string, now []string) string {
	if lane != cards.LaneNow {
		return lane
	}
	for _, p := range now {
		if p == "*" || strings.HasPrefix(id, p) {
			return lane
		}
	}
	return cards.LaneToday
}

// state is the mode as the watcher sees it: when it was set, whether it was the same mode pressed again, and what it takes back.
type state struct {
	Mode      string `json:"mode"`
	UpdatedAt int64  `json:"updatedAt"`
	Again     bool   `json:"again"`
	Undoes    int64  `json:"undoes"`
}

// changed is rule 2: a change needs a previous value and a different mode, or a press that says again, or an Undo.
func changed(prev *state, next state) bool {
	return prev != nil && prev.UpdatedAt != next.UpdatedAt && (prev.Mode != next.Mode || next.Again || next.Undoes != 0)
}

// request is one door request of rule 3.
type request struct {
	Key      string          `json:"key"`
	Kind     string          `json:"kind"`
	Args     json.RawMessage `json:"args"`
	IssuedAt int64           `json:"issuedAt"`
	Device   string          `json:"device"`
}

// requests is rule 3: the mode's actions, keyed by mode, the time it was set and the index. A list is told when and by
// whom the mode was set and what stays as it is. An Undo runs no action of the mode it goes back to, only home.undo.
func requests(r mode.Row) []request {
	one := func(i int, kind string, args json.RawMessage) request {
		return request{Key: fmt.Sprintf("mode:%s:%d:%d", r.Mode, r.At, i), Kind: kind, Args: args, IssuedAt: r.At, Device: "hub"}
	}
	if r.Undoes != 0 {
		return []request{one(0, "home.undo", json.RawMessage(fmt.Sprintf(`{"at":%d}`, r.Undoes)))}
	}
	out := []request{}
	for i, a := range modes[r.Mode].Actions {
		args := a.Args
		if a.Kind == "home.run" {
			var all map[string]any
			json.Unmarshal(a.Args, &all) // modes.json is our own and tested
			keep := r.Keep
			if keep == nil {
				keep = []string{}
			}
			all["at"], all["by"], all["keep"] = r.At, r.By, keep
			args, _ = json.Marshal(all)
		}
		out = append(out, one(i, a.Kind, args))
	}
	return out
}

// Rules is what GET /v1/mode/rules returns (rule 4).
type Rules struct {
	Mode    string   `json:"mode"`
	Since   int64    `json:"since"`
	By      string   `json:"by,omitempty"` // who set it
	Now     []string `json:"now"`
	Volume  string   `json:"volume"`
	PCBuild string   `json:"pcBuild"`
}

func rules(m string, since int64) Rules {
	e := modes[m]
	return Rules{Mode: m, Since: since, Now: e.Now, Volume: e.Volume, PCBuild: e.PCBuild}
}

// Route is the feed's route for the mode that is set now. It reads the mode each time, so a change shows at once.
func Route(s *store.Store) func(cards.Card) string {
	return func(c cards.Card) string {
		m, _, err := mode.Current(s)
		if err != nil {
			log.Printf("moderules: route: %v", err)
			return c.Lane
		}
		return route(c.Lane, c.ID, modes[m].Now)
	}
}

// watcher looks at the mode and sends the actions of a change through the door.
type watcher struct {
	s    *store.Store
	d    *actions.Door
	prev *state
}

// tick is one look at the mode. The first look is never a change, so a restart runs nothing.
func (w *watcher) tick() {
	row, err := mode.Now(w.s)
	if err != nil {
		log.Printf("moderules: read mode: %v", err)
		return
	}
	next := state{Mode: row.Mode, UpdatedAt: row.At, Again: row.Again, Undoes: row.Undoes}
	if changed(w.prev, next) {
		for _, r := range requests(row) {
			status, detail, err := w.d.Run(r.Key, r.Kind, r.Args, r.IssuedAt, r.Device)
			switch {
			case err != nil:
				log.Printf("moderules: %s: %v", r.Key, err)
			case status != "done":
				log.Printf("moderules: %s: %s %s", r.Key, status, detail)
			}
		}
	}
	w.prev = &next
}

// tickEvery is how often the watcher looks at the mode. A var so the test can run it fast.
var tickEvery = 2 * time.Second

// Watch sets the feed's route and starts the watcher. It looks at once when the door set the mode, and every tickEvery.
// The returned stop ends the watcher and waits until it has left its last look, so no store read follows it.
func Watch(s *store.Store, d *actions.Door, f *feed.Feed) (stop func()) {
	f.SetRoute(Route(s))
	w := &watcher{s: s, d: d}
	poke, was := make(chan struct{}, 1), d.After
	d.After = func(key, kind, status, detail string) {
		if was != nil {
			was(key, kind, status, detail)
		}
		if strings.HasPrefix(kind, "mode.") {
			select {
			case poke <- struct{}{}:
			default: // a look is already due
			}
		}
	}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(tickEvery)
		defer t.Stop()
		w.tick() // the mode as it stands, so the first press after a start is a change
		for {
			select {
			case <-quit:
				return
			case <-t.C:
			case <-poke:
			}
			select {
			case <-quit: // a tick that was ready when stop was called does not read
				return
			default:
				w.tick()
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(quit) })
		<-done
	}
}

// ended is rule 5: whether a mode set at setAt ends by itself by t, when it is local (HH:MM) at home.
func ended(m string, setAt, t int64, local string) bool {
	until := modes[m].Until
	if until == "" || local < until {
		return false
	}
	now, err := time.Parse("15:04", local)
	end, err2 := time.Parse("15:04", until)
	if err != nil || err2 != nil {
		return false
	}
	t -= t % 60_000 // local has no seconds
	return setAt < t-now.Sub(end).Milliseconds()
}

// Morning ends Sleep at its hour, back to Home: a line of the house says what time it is there.
func Morning(s *store.Store, d *actions.Door) func(mirror.Line) {
	var told atomic.Int64
	return func(l mirror.Line) {
		if l.Type != "tick" {
			return
		}
		row, err := mode.Now(s)
		if err != nil || told.Load() == row.At || !ended(row.Mode, row.At, l.T, l.Local) {
			return
		}
		told.Store(row.At)
		if status, detail, err := d.Run(fmt.Sprintf("morning:%d", row.At), "mode.set", json.RawMessage(`{"mode":"home"}`), l.T, mode.Morning); err != nil || status != "done" {
			log.Printf("moderules: morning: %s %s %v", status, detail, err)
		}
	}
}

// Routes serves GET /v1/mode/rules. Register it on the mux that sync.Routes guards, so the Bearer token covers it.
func Routes(mux *http.ServeMux, s *store.Store) {
	mux.HandleFunc("GET /v1/mode/rules", func(w http.ResponseWriter, r *http.Request) {
		row, err := mode.Now(s)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		out := rules(row.Mode, row.At)
		out.By = row.By
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	})
}
