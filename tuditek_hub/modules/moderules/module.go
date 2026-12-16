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
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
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

// state is the mode and when it was set, as the watcher sees it.
type state struct {
	Mode      string
	UpdatedAt int64
}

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

// changed is rule 2: a change needs a previous value and a different mode.
func changed(prev *state, next state) bool {
	return prev != nil && prev.Mode != next.Mode
}

// request is one door request of rule 3.
type request struct {
	Key      string          `json:"key"`
	Kind     string          `json:"kind"`
	Args     json.RawMessage `json:"args"`
	IssuedAt int64           `json:"issuedAt"`
	Device   string          `json:"device"`
}

// requests is rule 3: the mode's actions, keyed by mode, the time it was set and the index.
func requests(m string, setAt int64) []request {
	out := []request{}
	for i, a := range modes[m].Actions {
		out = append(out, request{Key: fmt.Sprintf("mode:%s:%d:%d", m, setAt, i), Kind: a.Kind, Args: a.Args, IssuedAt: setAt, Device: "hub"})
	}
	return out
}

// Rules is what GET /v1/mode/rules returns (rule 4).
type Rules struct {
	Mode    string   `json:"mode"`
	Since   int64    `json:"since"`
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
	m, at, err := mode.Current(w.s)
	if err != nil {
		log.Printf("moderules: read mode: %v", err)
		return
	}
	next := state{Mode: m, UpdatedAt: at}
	if changed(w.prev, next) {
		for _, r := range requests(m, at) {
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

// Watch sets the feed's route and starts the watcher, which looks at the mode every tickEvery (there is no change hook).
// The returned stop ends the watcher and waits until it has left its last look, so no store read follows it.
func Watch(s *store.Store, d *actions.Door, f *feed.Feed) (stop func()) {
	f.SetRoute(Route(s))
	w := &watcher{s: s, d: d}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(tickEvery)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
				select {
				case <-quit: // a tick that was ready when stop was called does not read
					return
				default:
					w.tick()
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(quit) })
		<-done
	}
}

// Routes serves GET /v1/mode/rules. Register it on the mux that sync.Routes guards, so the Bearer token covers it.
func Routes(mux *http.ServeMux, s *store.Store) {
	mux.HandleFunc("GET /v1/mode/rules", func(w http.ResponseWriter, r *http.Request) {
		m, at, err := mode.Current(s)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(rules(m, at))
	})
}
