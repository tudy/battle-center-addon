package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/crypt"
	"github.com/tudy/tuditek-hub/core/ha/keys"
	"github.com/tudy/tuditek-hub/core/people"
)

// What one scan brings beside the Hub's own key (contract/live part 6): a key for Home Assistant. Home Assistant lets only a
// person's own sign-in make one, so its owner switches this on once on /pair/, and the hub then holds a key of theirs to make
// the others with. It can do what they can do there, so it is kept sealed, and only that person's devices get one.

const (
	houseState = "house_keys"
	askHouse   = 5 * time.Second // pairing waits no longer than this for Home Assistant
	sweepHouse = time.Minute
)

var (
	errNoHubKey  = errors.New("the Hub has no key of its own to keep secrets with")
	errNoPerson  = errors.New("add a person first: the keys are for their devices")
	errNotSigned = errors.New("sign in with Home Assistant to switch this on")
)

// stateStore is the part of core/store that HouseKeys keeps its secrets in, sealed.
type stateStore interface {
	SaveState(id string, data []byte) error
	States(prefix string) (map[string][]byte, error)
}

// HouseKeys makes and removes the devices' keys for Home Assistant. Make one with NewHouseKeys.
type HouseKeys struct {
	bases []string // Home Assistant's addresses as the hub reaches it
	s     stateStore
	seal  []byte // the hub's sealing key; none: it can't be switched on
	d     *Devices
	dir   *people.Directory

	mu sync.Mutex // held while Home Assistant is asked, so no key is made that nobody writes down
	f  houseFile
}

type houseFile struct {
	Person string           `json:"person"`          // whose keys these are
	Token  string           `json:"token"`           // the hub's own key; "" is off
	Number string           `json:"number"`          // what Home Assistant knows it by
	Port   string           `json:"port,omitempty"`  // of the address that answered
	Given  map[string]given `json:"given,omitempty"` // by device; the keys themselves are not kept
	Late   []string         `json:"late,omitempty"`  // numbers still to remove there
}

type given struct {
	Number string `json:"number"`
	Person string `json:"person"`
}

// House is what the claim answers about Home Assistant: where it is, and a key or the reason for none.
type House struct {
	Addresses []string `json:"addresses"`
	Key       string   `json:"key"`
	Why       string   `json:"why,omitempty"` // off, house, person or away
}

// NewHouseKeys reads what was kept in s. haURL holds Home Assistant's addresses, separated by spaces.
func NewHouseKeys(s stateStore, seal []byte, haURL string, d *Devices, dir *people.Directory) *HouseKeys {
	h := &HouseKeys{bases: strings.Fields(haURL), s: s, seal: seal, d: d, dir: dir}
	kept, err := s.States(houseState)
	if err != nil {
		log.Printf("house keys: %v", err)
	}
	if raw := kept[""]; len(raw) > 0 && seal != nil {
		b, err := base64.StdEncoding.DecodeString(string(raw))
		if err == nil {
			b, err = crypt.Open(seal, b)
		}
		if err == nil {
			err = json.Unmarshal(b, &h.f)
		}
		if err != nil {
			log.Printf("house keys: what was kept can't be opened; switch it on again on /pair/")
			h.f = houseFile{}
		}
		if h.f.Given == nil {
			h.f.Given = map[string]given{}
		}
	}
	return h
}

// save seals f into the store. Call it with mu held.
func (h *HouseKeys) save() error {
	b, err := json.Marshal(h.f)
	if err != nil {
		return err
	}
	if b, err = crypt.Seal(h.seal, b); err != nil {
		return err
	}
	return h.s.SaveState(houseState, []byte(base64.StdEncoding.EncodeToString(b)))
}

func keyName(what string) string { // Home Assistant refuses a name it has already
	return what + " · TudiTek Hub · " + time.Now().Format("2006-01-02 15:04:05.000")
}

// On makes the hub's own key with the sign-in of Home Assistant's owner. person "" is the one added first.
func (h *HouseKeys) On(ctx context.Context, signIn, person string) error {
	if h.seal == nil {
		return errNoHubKey
	}
	if person == "" {
		if ps := h.dir.List(); len(ps) > 0 {
			person = ps[0].ID
		}
	}
	if _, ok := h.dir.ByID(person); !ok {
		return errNoPerson
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.f.Token != "" && h.f.Person == person {
		return nil
	}
	if h.f.Token != "" {
		if err := h.off(ctx); err != nil {
			return err
		}
	}
	key, number, base, err := keys.Make(ctx, h.bases, signIn, keyName("Pairing"))
	if err != nil {
		return err
	}
	h.f = houseFile{Person: person, Token: key, Number: number, Port: portOf(base), Given: map[string]given{}}
	if err := h.save(); err != nil {
		h.f = houseFile{}
		_ = keys.Drop(ctx, h.bases, signIn, number) // not written down, so not left behind
		return err
	}
	return nil
}

// Off removes every key the hub made, its own last. When Home Assistant does not answer, nothing is forgotten and it stays on.
func (h *HouseKeys) Off(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.off(ctx)
}

func (h *HouseKeys) off(ctx context.Context) error {
	if h.f.Token == "" {
		return nil
	}
	for id, g := range h.f.Given {
		h.f.Late = append(h.f.Late, g.Number)
		delete(h.f.Given, id)
	}
	err := h.dropLate(ctx)
	if err == nil {
		// The answer may not come: the key that asks is the one that goes. Then a second try finds the sign-in gone.
		if err = keys.Drop(ctx, h.bases, h.f.Token, h.f.Number); err != nil {
			err = keys.Drop(ctx, h.bases, h.f.Token, h.f.Number)
		}
	}
	if err != nil && !errors.Is(err, keys.ErrSignIn) {
		_ = h.save() // what went so far
		return err
	}
	if err != nil && len(h.f.Late) > 0 {
		log.Printf("house keys: the Hub's own key was removed in Home Assistant; %d devices still have theirs (your profile there, Security)", len(h.f.Late))
	}
	h.f = houseFile{}
	return h.save()
}

// dropLate removes what is still to be removed, and keeps what would not go. Call it with mu held.
func (h *HouseKeys) dropLate(ctx context.Context) error {
	for len(h.f.Late) > 0 {
		if err := keys.Drop(ctx, h.bases, h.f.Token, h.f.Late[0]); err != nil {
			return err
		}
		h.f.Late = h.f.Late[1:]
	}
	return nil
}

// Status says whether it is on, and for whom.
func (h *HouseKeys) Status() (on bool, person string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.f.Token != "", h.f.Person
}

// Give makes device its key, in place of one it had, or says why not (rule 27).
func (h *HouseKeys) Give(ctx context.Context, device, name string) (key, why string) {
	person := personOf(h.dir, device)
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.f.Token == "":
		return "", "off"
	case person == "":
		return "", "house"
	case person != h.f.Person:
		return "", "person"
	}
	key, number, _, err := keys.Make(ctx, h.bases, h.f.Token, keyName(name))
	if errors.Is(err, keys.ErrSignIn) { // somebody removed the hub's key in Home Assistant
		log.Printf("house keys: Home Assistant no longer takes the Hub's key; switch it on again on /pair/")
		h.f = houseFile{}
		_ = h.save()
		return "", "off"
	}
	if err != nil {
		log.Printf("house keys: %v", err)
		return "", "away"
	}
	if old, had := h.f.Given[device]; had {
		h.f.Late = append(h.f.Late, old.Number)
	}
	h.f.Given[device] = given{number, person}
	if err := h.save(); err != nil {
		log.Printf("house keys: %v", err)
		delete(h.f.Given, device)
		_ = keys.Drop(ctx, h.bases, h.f.Token, number)
		return "", "away"
	}
	if len(h.f.Late) > 0 && h.dropLate(ctx) == nil { // else the next sweep does
		_ = h.save()
	}
	return key, ""
}

// Sweep removes the keys of devices that are gone for good or somebody else's now.
func (h *HouseKeys) Sweep(ctx context.Context) {
	known := map[string]Info{}
	for _, i := range h.d.List() {
		known[i.ID] = i
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.f.Token == "" {
		return
	}
	for id, g := range h.f.Given {
		if i, ok := known[id]; !ok || i.Revoked && i.UndoTill == 0 || personOf(h.dir, id) != g.Person {
			h.f.Late = append(h.f.Late, g.Number)
			delete(h.f.Given, id)
		}
	}
	if len(h.f.Late) == 0 {
		return
	}
	if err := h.dropLate(ctx); err != nil {
		log.Printf("house keys: a key is not removed yet: %v", err)
	}
	_ = h.save()
}

// Watch sweeps once a minute until ctx ends.
func (h *HouseKeys) Watch(ctx context.Context) {
	t := time.NewTicker(sweepHouse)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			in, cancel := context.WithTimeout(ctx, askHouse)
			h.Sweep(in)
			cancel()
		}
	}
}

func portOf(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	if u.Port() == "" && u.Scheme == "http" {
		return "80"
	}
	return u.Port()
}

// addresses are the hosts of hubs at Home Assistant's port.
func (h *HouseKeys) addresses(hubs []string) []string {
	port := "8123"
	if h != nil {
		h.mu.Lock()
		if h.f.Port != "" {
			port = h.f.Port
		}
		h.mu.Unlock()
	}
	out := []string{}
	for _, a := range hubs {
		u, err := url.Parse(a)
		if err != nil || u.Hostname() == "" {
			continue
		}
		host := u.Hostname()
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		out = append(out, u.Scheme+"://"+host+":"+port)
	}
	return out
}

// forDevice is the house as a device gets it.
func (p *Pairing) forDevice(ctx context.Context, hubs []string, device, name string) House {
	out := House{Addresses: p.House.addresses(hubs), Why: "off"}
	if p.House != nil {
		ctx, cancel := context.WithTimeout(ctx, askHouse)
		defer cancel()
		out.Key, out.Why = p.House.Give(ctx, device, name)
	}
	return out
}

// houseRoutes adds the switch on /pair/ and the call of a device that was paired before.
func (p *Pairing) houseRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/pair/house", func(w http.ResponseWriter, r *http.Request) {
		id, ok := p.d.Who(Bearer(r))
		if !ok {
			http.Error(w, "only a device's own key may do this", 403)
			return
		}
		name, _ := p.d.Name(Bearer(r))
		writePairJSON(w, 200, p.forDevice(r.Context(), p.hosts(r), id, name))
	})
	owner := func(w http.ResponseWriter, r *http.Request) bool {
		if _, isDevice := p.d.Who(Bearer(r)); isDevice || p.House == nil {
			http.Error(w, "only the owner may do this", 403)
			return false
		}
		return true
	}
	signedIn := func(r *http.Request) bool { return r.Context().Value(ownerKey{}) != nil }
	say := func(w http.ResponseWriter, r *http.Request) {
		on, person := p.House.Status()
		writePairJSON(w, 200, map[string]any{"on": on, "person": person, "signedIn": signedIn(r)})
	}
	mux.HandleFunc("GET /v1/pair/house", func(w http.ResponseWriter, r *http.Request) {
		if owner(w, r) {
			say(w, r)
		}
	})
	// The switch. On gives new access to somebody's Home Assistant account, so it takes that account's own sign-in.
	mux.HandleFunc("PUT /v1/pair/house", func(w http.ResponseWriter, r *http.Request) {
		if !owner(w, r) {
			return
		}
		var body struct {
			On     *bool  `json:"on"`
			Person string `json:"person"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || body.On == nil {
			http.Error(w, `send {"on": true} or {"on": false}`, 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*askHouse)
		defer cancel()
		var err error
		switch {
		case !*body.On:
			err = p.House.Off(ctx)
		case !signedIn(r):
			err = errNotSigned
		default:
			err = p.House.On(ctx, Bearer(r), body.Person)
		}
		switch {
		case err == nil:
			say(w, r)
		case errors.Is(err, errNotSigned):
			http.Error(w, err.Error(), 403)
		case errors.Is(err, errNoHubKey), errors.Is(err, errNoPerson):
			http.Error(w, err.Error(), 409)
		default:
			log.Printf("house keys: %v", err)
			http.Error(w, "Home Assistant did not do it", 502)
		}
	})
}
