package main

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/ha"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/shadow"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/home"
	"github.com/tudy/tuditek-hub/modules/things"
)

// practiceRest is how long the practice copy stays up after the last request to its port.
const practiceRest = 24 * time.Hour

// practice is the practice copy of the hub on SHADOW_PORT. It did most of the hub's idle work for nobody (VF19), so it
// starts with the first request to its port and stops after a day without one.
type practice struct {
	h     *hub
	th    *things.Module
	tacts http.Handler
	house *relay // nil without a Home Assistant token
	now   func() time.Time

	mu    sync.Mutex
	up    *awake // nil while it rests
	open  int    // requests being answered
	asked time.Time
}

// awake is the copy while it runs.
type awake struct {
	bg      *background
	handler http.Handler
	store   *store.Store
	copy    *shadow.Copy
}

func newPractice(h *hub, th *things.Module, tacts http.Handler) *practice {
	p := &practice{h: h, th: th, tacts: tacts, now: time.Now}
	if h.mirror != nil {
		p.house = &relay{Mirror: h.mirror}
		h.mirror.Subscribe(p.house.line)
	}
	h.bg.wait.Add(1)
	go func() {
		defer h.bg.wait.Done()
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-h.bg.ctx.Done():
				return
			case <-t.C:
				p.rest()
			}
		}
	}()
	return p
}

// ServeHTTP answers from the copy, started first when it rests.
func (p *practice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	if err := p.start(); err != nil {
		p.mu.Unlock()
		log.Printf("practice copy: %v", err)
		http.Error(w, "the practice copy did not start", 500)
		return
	}
	up := p.up.handler
	p.open++
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.open--
		p.asked = p.now()
	}()
	up.ServeHTTP(w, r)
}

// Refresh copies what is new in the live store, and starts the copy when it rests.
func (p *practice) Refresh() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.start(); err != nil {
		return 0, err
	}
	return p.up.copy.Refresh()
}

// daily is the nightly Refresh. A copy that rests is left alone: it reads everything when it starts.
func (p *practice) daily() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.up == nil {
		return
	}
	if _, err := p.up.copy.Refresh(); err != nil {
		log.Printf("shadow refresh: %v", err)
	}
}

// start wires the copy and fills it. Call it with p.mu held.
func (p *practice) start() error {
	if p.up != nil {
		return nil
	}
	// The copy lives in a nameless file that SQLite makes and that is gone with it, so no plain copy stays on disk.
	// In memory it took 2.4 times its size (VF14).
	ss, err := store.OpenStore(store.Nameless)
	if err != nil {
		return err
	}
	up := &awake{store: ss, copy: shadow.New(p.h.live, ss)}
	if _, err := up.copy.Refresh(); err != nil {
		ss.Close()
		return err
	}
	c := p.h.c
	reg := actions.NewRegistry()
	if c.HAToken != "" {
		ha.Register(reg, ha.New(c.HAAPI, c.HAToken))
	}
	var house home.Source // stays nil, not a nil relay in it, without a token
	if p.house != nil {
		house = p.house
	}
	ctx, cancel := context.WithCancel(p.h.bg.ctx)
	up.bg = &background{ctx: ctx, cancel: cancel}
	routes, watch := p.h.releaseCard()
	h, fd := wire(up.bg, onPort(c, c.ShadowPort), ss, p.th, p.tacts, reg, reg.Shadow(), p.h.devices, p.h.people, p.h.house, house, p.h.key, routes)
	up.handler = h
	if p.house != nil {
		watch(p.house, fd)
		p.house.now()
	}
	p.th.Feeds(p.h.fd, fd)
	p.up, p.asked = up, p.now()
	return nil
}

// rest stops a copy nobody asked anything for a day.
func (p *practice) rest() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.up != nil && p.open == 0 && p.now().Sub(p.asked) >= practiceRest {
		p.stop()
	}
}

// Close stops the copy for good.
func (p *practice) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.up != nil {
		p.stop()
	}
}

// stop needs p.mu held.
func (p *practice) stop() {
	p.th.Feeds(p.h.fd)
	if p.house != nil {
		p.house.drop()
	}
	p.up.bg.stop()
	if err := p.up.store.Close(); err != nil {
		log.Printf("practice copy: %v", err)
	}
	p.up = nil
}

// relay is the house as the practice copy hears it: a mirror keeps its listeners for good, the copy's come and go.
type relay struct {
	*mirror.Mirror
	mu   sync.RWMutex
	subs []func(mirror.Line)
}

// Subscribe calls f for every line until drop.
func (r *relay) Subscribe(f func(mirror.Line)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subs = append(r.subs, f)
}

func (r *relay) line(l mirror.Line) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, f := range r.subs {
		f(l)
	}
}

// drop forgets the listeners, once none of them is at work.
func (r *relay) drop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subs = nil
}

// now tells new listeners how the house stands; the mirror's own snapshot came when it connected.
func (r *relay) now() {
	if states, stale, _ := r.Entities(); !stale {
		t := time.Now()
		r.line(mirror.Line{Type: "snapshot", T: t.UnixMilli(), Local: t.In(r.TimeZone()).Format("15:04"), States: states})
	}
}
