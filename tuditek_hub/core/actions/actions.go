// Package actions is the hub's one door for actions. Every tap from a phone, tablet or the PC comes through
// POST /v1/actions: a kind is refused when unknown, unsafe or run elsewhere; a key seen in the last 7 days is a
// duplicate; an action issued more than 2 minutes ago is stale. Every result is appended to the store as action_log.
package actions

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
)

const (
	keyTable   = "action_key" // keys of actions that ran; read back by Store.Seen
	logTable   = "action_log" // append only; moves to the feed log when HB5 lands
	keyKeep    = 7 * 24 * time.Hour
	staleAfter = 120 * time.Second // rule 6 in contract/routines/README.md
)

type kind struct {
	where string
	safe  bool
	run   func(args json.RawMessage) error
}

// Registry holds the kinds the hub accepts. Modules register their kinds at start-up.
type Registry struct {
	kinds    map[string]kind
	entities func() (any, error) // the catalog's entity list; nil means none
	shadow   bool                // set by Shadow: decided like live, logged as "would have run", never run
}

func NewRegistry() *Registry { return &Registry{kinds: map[string]kind{}} }

// Shadow returns the same kinds for the Preview hub: every accepted action is logged as "would have run" and
// its run function is never called, so nothing reaches Home Assistant. Reads (the entity list) still work.
func (r *Registry) Shadow() *Registry {
	return &Registry{kinds: r.kinds, entities: r.entities, shadow: true}
}

// SetEntities sets the function that fills the catalog's entities (for example the Home Assistant list).
func (r *Registry) SetEntities(fn func() (any, error)) { r.entities = fn }

// Register adds a kind that runs on "hub" or "device". safe false marks a desk-only kind, which the door refuses.
// A wrong registration panics at start-up, where it is found at once.
func (r *Registry) Register(name, where string, safe bool, run func(args json.RawMessage) error) {
	if where != "hub" && where != "device" {
		panic(fmt.Sprintf("action %q: where must be hub or device, not %q", name, where))
	}
	if _, dup := r.kinds[name]; dup {
		panic(fmt.Sprintf("action %q registered twice", name))
	}
	r.kinds[name] = kind{where, safe, run}
}

// Kinds returns the registered kind names in order.
func (r *Registry) Kinds() []string {
	out := make([]string, 0, len(r.kinds))
	for n := range r.kinds {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

type request struct {
	Key      string          `json:"key"`
	Kind     string          `json:"kind"`
	Args     json.RawMessage `json:"args"`
	IssuedAt int64           `json:"issuedAt"` // epoch milliseconds, set by the device
	Device   string          `json:"device"`
}

type result struct {
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// Door decides each action. The mutex makes check, run and record one step, so two taps with one key never both run.
type Door struct {
	mu  sync.Mutex
	s   *store.Store
	reg *Registry
	now func() time.Time
	// Caller names the device the request's key was enrolled as; nil means no device keys are checked (tests).
	Caller func(*http.Request) (string, bool)
}

// Do decides one request and records it.
func (d *Door) Do(r request) (result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	nowMs := d.now().UnixMilli()
	res, ran, err := d.decide(r, nowMs)
	if err != nil {
		return result{}, err
	}
	entry, err := json.Marshal(map[string]any{
		"key": r.Key, "kind": r.Kind, "device": r.Device, "status": res.Status, "detail": res.Detail,
		"args": r.Args, "untrusted": true, // args come from outside the hub
	})
	if err != nil {
		return result{}, err
	}
	// One row per event: the store ignores a repeat of table, id, time and device, so a duplicate needs its own id.
	cs := []store.Change{{Table: logTable, ID: fmt.Sprintf("%s:%s:%d", r.Key, res.Status, d.now().UnixNano()), UpdatedAt: nowMs, DeviceID: r.Device, Data: entry}}
	if ran {
		cs = append(cs, store.Change{Table: keyTable, ID: r.Key, UpdatedAt: nowMs, DeviceID: r.Device})
	}
	_, err = d.s.Add(cs)
	return res, err
}

func (d *Door) decide(r request, nowMs int64) (result, bool, error) {
	k, known := d.reg.kinds[r.Kind]
	switch {
	case !known:
		return result{"refused", "unknown kind"}, false, nil
	case k.where != "hub":
		return result{"refused", "runs on a device; the hub does not forward it"}, false, nil
	case !k.safe:
		return result{"refused", "desk only: not run from a phone"}, false, nil
	}
	seen, err := d.s.Seen(keyTable, r.Key, nowMs-int64(keyKeep/time.Millisecond))
	if err != nil {
		return result{}, false, err
	}
	if seen {
		return result{"duplicate", "this key already ran"}, false, nil
	}
	if nowMs-r.IssuedAt > int64(staleAfter/time.Millisecond) {
		return result{"stale", "issued more than 2 minutes ago; not run"}, false, nil
	}
	if d.reg.shadow {
		return result{"would have run", "shadow hub: not sent to the house"}, true, nil
	}
	if err := k.run(r.Args); err != nil {
		return result{"refused", "failed: " + err.Error()}, false, nil
	}
	return result{"done", ""}, true, nil
}

// Routes registers POST /v1/actions and GET /v1/actions/catalog on mux and returns the door.
// Register them on the same mux that sync.Routes guards, so the Bearer token covers them too.
func Routes(mux *http.ServeMux, s *store.Store, reg *Registry) *Door {
	d := &Door{s: s, reg: reg, now: time.Now}
	mux.HandleFunc("POST /v1/actions", func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if req.Key == "" || req.Kind == "" {
			http.Error(w, "key and kind are required", 400)
			return
		}
		if d.Caller != nil {
			if name, ok := d.Caller(r); ok {
				if req.Device == "" {
					req.Device = name
				} else if req.Device != name {
					http.Error(w, "device does not match its key", 403)
					return
				}
			}
		}
		res, err := d.Do(req)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(res)
	})
	mux.HandleFunc("GET /v1/actions/catalog", func(w http.ResponseWriter, r *http.Request) {
		var entities any = []any{}
		if reg.entities != nil {
			v, err := reg.entities()
			if err != nil {
				http.Error(w, "entities: "+err.Error(), 502)
				return
			}
			entities = v
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"kinds": reg.Kinds(), "entities": entities})
	})
	return d
}
