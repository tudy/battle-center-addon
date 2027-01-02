// Package actions is the hub's one door for actions. Every tap from a phone, tablet or the PC comes through
// POST /v1/actions: a kind is refused when unknown, unsafe or run elsewhere; a key seen in the last 7 days is a
// duplicate; an action issued more than 2 minutes ago is stale. Every result is appended to the store as action_log.
// A kind that Home Assistant does may take long: it holds up only its own key, and a tap is answered after a second (VF19).
package actions

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"runtime/debug"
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

// answerIn is how long a tap waits for Home Assistant. After that the door says the action was sent and goes on without the caller.
const answerIn = time.Second

// Sent is the detail of a "done" that came before Home Assistant answered (contract/routines, "Calls").
const Sent = "sent; Home Assistant has not answered yet"

// ErrNoAnswer is what a run function wraps when the action was sent and no answer came: it may have been done, so its key is used up.
var ErrNoAnswer = errors.New("sent, but no answer came")

type kind struct {
	where string
	safe  bool
	house bool // done by Home Assistant, which may take long
	run   func(args json.RawMessage, device string) error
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
	r.RegisterBy(name, where, safe, func(args json.RawMessage, _ string) error { return run(args) })
}

// RegisterBy is Register for a kind that writes down which device asked (the name of its key).
func (r *Registry) RegisterBy(name, where string, safe bool, run func(args json.RawMessage, device string) error) {
	if where != "hub" && where != "device" {
		panic(fmt.Sprintf("action %q: where must be hub or device, not %q", name, where))
	}
	if _, dup := r.kinds[name]; dup {
		panic(fmt.Sprintf("action %q registered twice", name))
	}
	r.kinds[name] = kind{where: where, safe: safe, run: run}
}

// RegisterHouse adds a safe kind that the hub asks Home Assistant to do. Two of them may run at the same time.
func (r *Registry) RegisterHouse(name string, run func(args json.RawMessage) error) {
	r.Register(name, "hub", true, run)
	k := r.kinds[name]
	k.house = true
	r.kinds[name] = k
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

// Door decides each action. Check, run and record are one step for a key, so two taps with one key never both run.
type Door struct {
	mu   sync.Mutex // guards busy
	busy map[string]chan struct{}
	own  sync.Mutex // the hub's own kinds run one at a time: they read a row and write it
	late sync.WaitGroup
	s    *store.Store
	reg  *Registry
	now  func() time.Time
	// Caller names the device the request's key was enrolled as; nil means no device keys are checked (tests).
	Caller func(*http.Request) (string, bool)
	// After is told what came of each request, once the door is free again; nil means nobody listens. Set it at start-up.
	After func(key, kind, status, detail string)
}

// Do decides one request and records it.
func (d *Door) Do(r request) (result, error) {
	res, err := d.do(r)
	if err == nil && d.After != nil {
		d.After(r.Key, r.Kind, res.Status, res.Detail)
	}
	return res, err
}

// send is Do for a caller who waits: a house action that takes longer than answerIn is answered with Sent and goes on.
func (d *Door) send(r request) (result, error) {
	if !d.reg.kinds[r.Kind].house {
		return d.Do(r)
	}
	res, err := result{}, errors.New("the action broke off")
	if d.Soon(func() {
		if res, err = d.Do(r); err != nil {
			log.Printf("actions: %s: %v", r.Key, err) // the caller may be gone by now
		}
	}) {
		return res, err
	}
	return result{"done", Sent}, nil
}

// Soon runs f and waits for it, but never longer than answerIn; f then goes on by itself. It reports whether f is done.
func (d *Door) Soon(f func()) bool {
	done := make(chan struct{})
	d.late.Add(1)
	go func() {
		defer d.late.Done()
		defer close(done)
		defer func() { // a request's own goroutine is caught by net/http; this one is not
			if p := recover(); p != nil {
				log.Printf("actions: %v\n%s", p, debug.Stack())
			}
		}()
		f()
	}()
	t := time.NewTimer(answerIn)
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-t.C:
		return false
	}
}

// Wait returns when everything Soon left running is done. Call it before closing the store.
func (d *Door) Wait() { d.late.Wait() }

// hold waits for its turn with key and returns what gives the turn back.
func (d *Door) hold(key string) (free func()) {
	for {
		d.mu.Lock()
		other, taken := d.busy[key]
		if !taken {
			mine := make(chan struct{})
			if d.busy == nil {
				d.busy = map[string]chan struct{}{}
			}
			d.busy[key] = mine
			d.mu.Unlock()
			return func() {
				d.mu.Lock()
				delete(d.busy, key)
				d.mu.Unlock()
				close(mine)
			}
		}
		d.mu.Unlock()
		<-other
	}
}

func (d *Door) do(r request) (result, error) {
	defer d.hold(r.Key)()
	if !d.reg.kinds[r.Kind].house {
		d.own.Lock()
		defer d.own.Unlock()
	}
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
	if err := k.run(r.Args, r.Device); errors.Is(err, ErrNoAnswer) {
		return result{"unknown", err.Error()}, true, nil
	} else if err != nil {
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
		res, err := d.send(req)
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
