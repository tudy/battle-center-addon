package auth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/people"
)

// Pairing (QR1, contract/pair): the owner shows a one-time code as a QR on the hub page, a device scans it and
// trades the code for its own key, so nobody types the setup token on a device. Codes live only in memory, only as
// a SHA-256, and are never logged. Each code says whose device it makes (BCX6h): a person's, or the house's.
const (
	PairTTL         = 5 * time.Minute // a code is gone this long after it was made
	PairLive        = 3               // at most this many unclaimed codes; a new one retires the oldest
	ClaimsPerMinute = 10              // claim attempts the hub takes in any minute, right or wrong
)

var (
	ErrBadCode      = errors.New("that code is not valid")
	ErrTooManyTries = errors.New("too many tries: wait a minute")
)

type pairCode struct {
	id      string
	made    time.Time
	claimed bool
	device  string // the name it paired, once claimed
	person  string // whose device it makes; "" is the house
	by      asker  // who made it
	hubs    []string
}

// Pairing hands out the codes. Make one with NewPairing.
type Pairing struct {
	Now   func() time.Time // the clock; tests move it
	Hosts []string         // hub addresses for the QR, home first then the Tailscale name (PAIR_HOSTS)
	House *HouseKeys       // the keys for Home Assistant; nil: none are given

	d     *Devices
	dir   *people.Directory // nil: every code is the house's (tests of the bare lifecycle)
	mu    sync.Mutex
	codes map[string]*pairCode // by hash(code)
	tries []time.Time          // claim attempts in the last minute
}

// NewPairing makes codes that enrol into d and link the device to its person in dir.
func NewPairing(d *Devices, dir *people.Directory, hosts []string) *Pairing {
	return &Pairing{Now: time.Now, Hosts: hosts, d: d, dir: dir, codes: map[string]*pairCode{}}
}

// prune drops codes past their five minutes. Call with mu held.
func (p *Pairing) prune(now time.Time) {
	for h, c := range p.codes {
		if !now.Before(c.made.Add(PairTTL)) {
			delete(p.codes, h)
		}
	}
}

// Make returns a new code for person's device ("" is the house), its id (for the page to ask how it went) and when
// it is gone.
func (p *Pairing) Make(person string) (id, code string, until time.Time, err error) {
	return p.make(person, asker{}, nil)
}

func (p *Pairing) make(person string, by asker, hubs []string) (id, code string, until time.Time, err error) {
	if id, err = random(9); err != nil {
		return
	}
	if code, err = random(16); err != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.Now()
	p.prune(now)
	live, oldest := 0, ""
	for h, c := range p.codes {
		if !c.claimed {
			live++
			if oldest == "" || c.made.Before(p.codes[oldest].made) {
				oldest = h
			}
		}
	}
	if live >= PairLive {
		delete(p.codes, oldest)
	}
	p.codes[hash(code)] = &pairCode{id: id, made: now, person: person, by: by, hubs: hubs}
	return id, code, now.Add(PairTTL), nil
}

// Claim spends code, enrols name and links the device to the code's person in the same step, returning the device's
// own key as Enroll does. A wrong, spent or expired code is ErrBadCode, all alike. A bad or taken name, or a link
// that fails, leaves the code unspent, so the device can try again.
func (p *Pairing) Claim(code, name string) (id, key string, err error) {
	id, key, _, err = p.claim(code, name, false)
	return id, key, err
}

// claim is Claim, and returns the addresses of the QR. again: the person said that the live device with this name is the one in
// their hand, so it gets the new key in place. It holds only when who made the code may remove that device.
func (p *Pairing) claim(code, name string, again bool) (id, key string, hubs []string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.Now()
	n := 0
	for _, t := range p.tries {
		if now.Sub(t) < time.Minute {
			p.tries[n] = t
			n++
		}
	}
	p.tries = p.tries[:n]
	if n >= ClaimsPerMinute {
		return "", "", nil, ErrTooManyTries
	}
	p.tries = append(p.tries, now)
	p.prune(now)
	c, ok := p.codes[hash(code)]
	if code == "" || !ok || c.claimed {
		return "", "", nil, ErrBadCode
	}
	if err := ValidName(name); err != nil {
		return "", "", nil, err
	}
	id, key, err = p.d.Enroll(name)
	if errors.Is(err, ErrNameTaken) && again {
		old, ok := p.d.named(name)
		if !ok || old.ReadOnly || !c.by.owner && !p.d.live(c.by.device) || !c.by.manages(old.ID, p.dir) {
			return "", "", nil, err
		}
		if key, err = p.d.rekey(old.ID); err != nil {
			return "", "", nil, err
		}
		c.claimed, c.device = true, name
		return old.ID, key, c.hubs, nil
	}
	if err != nil {
		return "", "", nil, err
	}
	if c.person != "" {
		if err := p.link(c.person, id); err != nil {
			p.d.drop(id) // no half-paired device: the key is cut off and the name freed for the next try
			return "", "", nil, err
		}
	}
	c.claimed, c.device = true, name
	return id, key, c.hubs, nil
}

func (p *Pairing) link(person, device string) error {
	if p.dir == nil {
		return people.ErrNotFound
	}
	return p.dir.Link(person, device)
}

// Status says how the code with this id went: "waiting", "claimed" (with the device name) or "gone", and whose
// device it makes.
func (p *Pairing) Status(id string) (state, device, person string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prune(p.Now())
	for _, c := range p.codes {
		if c.id == id {
			if c.claimed {
				return "claimed", c.device, c.person
			}
			return "waiting", "", c.person
		}
	}
	return "gone", "", ""
}

// Payload is what the QR holds. The setup token is never in it.
type Payload struct {
	V    int      `json:"v"`
	Hubs []string `json:"hubs"`
	Code string   `json:"code"`
}

// caller says who is pairing. Routes sit behind sync's guard, which has already refused unknown callers, so a caller
// that is not a device key is the owner (the setup token or a Home Assistant sign-in). A device key linked to a person
// pairs for that person only; any other device key (the house's, a read-only display) gets 403.
func (p *Pairing) caller(w http.ResponseWriter, r *http.Request) (person string, owner, ok bool) {
	key := Bearer(r)
	id, isDevice := p.d.Who(key)
	if !isDevice {
		return "", true, true
	}
	if p.dir != nil && !p.d.ReadOnly(key) {
		if who, linked := p.dir.ByDevice(id); linked {
			return who.ID, false, true
		}
	}
	http.Error(w, "only the owner or a person's own device can pair a device", 403)
	return "", false, false
}

// PairPerson is a person as the pair page shows it.
type PairPerson struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// PairDevice is a device and whose it is: Person "" is the house. Times are epoch seconds.
type PairDevice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Person   string `json:"person"`
	ReadOnly bool   `json:"readOnly"`
	Created  int64  `json:"created"`
	Seen     int64  `json:"seen"`
	UndoTill int64  `json:"undoUntil"` // above 0: it was removed, and this is how long that can be undone
}

// whose reads {person, name} from a request body: an existing person's id, or a new name to add, or neither (the
// house). An empty body is the house. ok false means the answer is written.
func (p *Pairing) whose(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		Person string `json:"person"`
		Name   string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "send {\"person\": id} or {\"name\": a new person} or nothing for the house", 400)
		return "", false
	}
	switch {
	case body.Name != "" && p.dir != nil:
		np, err := p.dir.Enroll(body.Name, "")
		if errors.Is(err, people.ErrBadName) {
			http.Error(w, err.Error(), 422)
			return "", false
		}
		if err != nil {
			http.Error(w, "could not save the person", 500)
			return "", false
		}
		return np.ID, true
	case body.Person != "":
		if p.dir == nil {
			http.Error(w, people.ErrNotFound.Error(), 404)
			return "", false
		}
		if _, found := p.dir.ByID(body.Person); !found {
			http.Error(w, people.ErrNotFound.Error(), 404)
			return "", false
		}
		return body.Person, true
	}
	return "", true
}

// list is the people a caller may see and the devices see lets through, with the ones whose removal can still be undone.
func (p *Pairing) list(person string, owner bool, see func(id string) bool) (ps []PairPerson, ds []PairDevice) {
	ps, ds = []PairPerson{}, []PairDevice{}
	if p.dir != nil {
		for _, x := range p.dir.List() {
			if owner || x.ID == person {
				ps = append(ps, PairPerson{ID: x.ID, Name: x.Name})
			}
		}
	}
	for _, dv := range p.d.List() {
		if (!dv.Revoked || dv.UndoTill > 0) && see(dv.ID) {
			ds = append(ds, PairDevice{dv.ID, dv.Name, personOf(p.dir, dv.ID), dv.ReadOnly, dv.Created, dv.Seen, dv.UndoTill})
		}
	}
	return ps, ds
}

// Routes adds the pairing calls (contract/pair): making a code and asking how it went, and the "Belongs to" list.
func (p *Pairing) Routes(mux *http.ServeMux) {
	p.houseRoutes(mux)
	mux.HandleFunc("POST /v1/pair/code", func(w http.ResponseWriter, r *http.Request) {
		person, owner, ok := p.caller(w, r)
		if !ok {
			return
		}
		if owner {
			if person, ok = p.whose(w, r); !ok {
				return
			}
		}
		self, _ := p.d.Who(Bearer(r))
		hubs := p.hosts(r)
		id, code, until, err := p.make(person, asker{owner: owner, device: self, person: person}, hubs)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writePairJSON(w, 201, map[string]any{"id": id, "expiresAt": until.UnixMilli(), "person": person, "payload": Payload{V: 1, Hubs: hubs, Code: code}})
	})
	mux.HandleFunc("GET /v1/pair/code/{id}", func(w http.ResponseWriter, r *http.Request) {
		person, owner, ok := p.caller(w, r)
		if !ok {
			return
		}
		state, device, whose := p.Status(r.PathValue("id"))
		if !owner && whose != person { // a person asks only about their own codes
			state, device, whose = "gone", "", ""
		}
		writePairJSON(w, 200, map[string]string{"state": state, "device": device, "person": whose})
	})
	mux.HandleFunc("GET /v1/pair/devices", func(w http.ResponseWriter, r *http.Request) {
		person, owner, ok := p.caller(w, r)
		if !ok {
			return
		}
		self, _ := p.d.Who(Bearer(r))
		a := asker{owner: owner, device: self, person: person}
		ps, ds := p.list(person, owner, func(id string) bool { return a.manages(id, p.dir) })
		writePairJSON(w, 200, map[string]any{"owner": owner, "me": person, "self": self, "people": ps, "devices": ds})
	})
	// PUT /v1/pair/devices/{id} says whose a device is. The owner may give any live device to anyone or the house; a
	// person may only give one of their own devices to the house. The change counts at the very next request.
	mux.HandleFunc("PUT /v1/pair/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		person, owner, ok := p.caller(w, r)
		if !ok {
			return
		}
		dev := r.PathValue("id")
		_, ds := p.list(person, owner, func(id string) bool { return id == dev && (owner || personOf(p.dir, id) == person) })
		found := len(ds) > 0 && ds[0].UndoTill == 0
		if !found {
			http.Error(w, ErrNotFound.Error(), 404)
			return
		}
		if !owner {
			var body struct {
				Person string `json:"person"`
				Name   string `json:"name"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || body.Name != "" || (body.Person != "" && body.Person != person) {
				http.Error(w, "your device can only be given to the house", 403)
				return
			}
			if err := p.link(body.Person, dev); err != nil {
				http.Error(w, "could not save", 500)
				return
			}
			w.WriteHeader(204)
			return
		}
		to, ok := p.whose(w, r)
		if !ok {
			return
		}
		if err := p.link(to, dev); err != nil {
			http.Error(w, "could not save", 500)
			return
		}
		w.WriteHeader(204)
	})
}

// hosts is Hosts, then the address the owner opened the page on if it is not already listed.
func (p *Pairing) hosts(r *http.Request) []string {
	out := append([]string{}, p.Hosts...)
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	self := scheme + r.Host
	for _, h := range out {
		if h == self {
			return out
		}
	}
	if r.Host != "" {
		out = append(out, self)
	}
	return out
}

// Wrap answers POST /v1/pair/claim, which carries no key (the code is the proof), and passes the rest to next.
func (p *Pairing) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/pair/claim" {
			next.ServeHTTP(w, r)
			return
		}
		var body struct {
			Code  string `json:"code"`
			Name  string `json:"name"`
			Again bool   `json:"again"` // "Yes, it is this phone"
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
			http.Error(w, "send {\"code\": ..., \"name\": ...}", 400) // never echo the body: it holds the code
			return
		}
		id, key, hubs, err := p.claim(body.Code, body.Name, body.Again)
		switch {
		case errors.Is(err, ErrTooManyTries):
			http.Error(w, err.Error(), 429)
		case errors.Is(err, ErrBadCode):
			http.Error(w, err.Error(), 401)
		case errors.Is(err, ErrNameRule):
			http.Error(w, err.Error(), 422)
		case errors.Is(err, ErrNameTaken):
			http.Error(w, err.Error(), 409)
		case err != nil:
			http.Error(w, "could not save the device", 500)
		default:
			writePairJSON(w, 201, map[string]any{"id": id, "key": key, "hubs": hubs, "house": p.forDevice(r.Context(), hubs, id, body.Name)})
		}
	})
}

func writePairJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
