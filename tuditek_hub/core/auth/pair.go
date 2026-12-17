package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"
)

// Pairing (QR1, contract/pair): the owner shows a one-time code as a QR on the hub page, a device scans it and
// trades the code for its own key, so nobody types the setup token on a device. Codes live only in memory, only as
// a SHA-256, and are never logged.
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
}

// Pairing hands out the codes. Make one with NewPairing.
type Pairing struct {
	Now   func() time.Time // the clock; tests move it
	Hosts []string         // hub addresses for the QR, home first then the Tailscale name (PAIR_HOSTS)

	d     *Devices
	mu    sync.Mutex
	codes map[string]*pairCode // by hash(code)
	tries []time.Time          // claim attempts in the last minute
}

// NewPairing makes codes that enrol into d.
func NewPairing(d *Devices, hosts []string) *Pairing {
	return &Pairing{Now: time.Now, Hosts: hosts, d: d, codes: map[string]*pairCode{}}
}

// prune drops codes past their five minutes. Call with mu held.
func (p *Pairing) prune(now time.Time) {
	for h, c := range p.codes {
		if !now.Before(c.made.Add(PairTTL)) {
			delete(p.codes, h)
		}
	}
}

// Make returns a new code, its id (for the page to ask how it went) and when it is gone.
func (p *Pairing) Make() (id, code string, until time.Time, err error) {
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
	p.codes[hash(code)] = &pairCode{id: id, made: now}
	return id, code, now.Add(PairTTL), nil
}

// Claim spends code and enrols name, returning the device's own key as Enroll does. A wrong, spent or expired code
// is ErrBadCode, all alike. A bad or taken name leaves the code unspent, so the device can try again.
func (p *Pairing) Claim(code, name string) (id, key string, err error) {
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
		return "", "", ErrTooManyTries
	}
	p.tries = append(p.tries, now)
	p.prune(now)
	c, ok := p.codes[hash(code)]
	if code == "" || !ok || c.claimed {
		return "", "", ErrBadCode
	}
	if err := ValidName(name); err != nil {
		return "", "", err
	}
	if id, key, err = p.d.Enroll(name); err != nil {
		return "", "", err
	}
	c.claimed, c.device = true, name
	return id, key, nil
}

// Status says how the code with this id went: "waiting", "claimed" (with the device name) or "gone".
func (p *Pairing) Status(id string) (state, device string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prune(p.Now())
	for _, c := range p.codes {
		if c.id == id {
			if c.claimed {
				return "claimed", c.device
			}
			return "waiting", ""
		}
	}
	return "gone", ""
}

// Payload is what the QR holds. The setup token is never in it.
type Payload struct {
	V    int      `json:"v"`
	Hubs []string `json:"hubs"`
	Code string   `json:"code"`
}

// Routes adds the owner's calls. They sit behind sync's guard, which has already refused unknown callers, so a
// caller that is not a device key is the owner (the setup token or a Home Assistant sign-in). Device keys get 403.
func (p *Pairing) Routes(mux *http.ServeMux) {
	owner := func(w http.ResponseWriter, r *http.Request) bool {
		if p.d.Check(Bearer(r)) {
			http.Error(w, "only the owner can pair a device", 403)
			return false
		}
		return true
	}
	mux.HandleFunc("POST /v1/pair/code", func(w http.ResponseWriter, r *http.Request) {
		if !owner(w, r) {
			return
		}
		id, code, until, err := p.Make()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writePairJSON(w, 201, map[string]any{"id": id, "expiresAt": until.UnixMilli(), "payload": Payload{V: 1, Hubs: p.hosts(r), Code: code}})
	})
	mux.HandleFunc("GET /v1/pair/code/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !owner(w, r) {
			return
		}
		state, device := p.Status(r.PathValue("id"))
		writePairJSON(w, 200, map[string]string{"state": state, "device": device})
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
			Code string `json:"code"`
			Name string `json:"name"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
			http.Error(w, "send {\"code\": ..., \"name\": ...}", 400) // never echo the body: it holds the code
			return
		}
		id, key, err := p.Claim(body.Code, body.Name)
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
			writePairJSON(w, 201, map[string]string{"id": id, "key": key})
		}
	})
}

func writePairJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
