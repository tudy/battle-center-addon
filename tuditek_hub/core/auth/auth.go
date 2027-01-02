// Package auth gives each device its own revocable key. Only a SHA-256 of each key is kept on disk.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/people"
)

var (
	ErrNotFound  = errors.New("no such device")
	ErrBadName   = errors.New("device name must be 1 to 80 characters")
	ErrNameTaken = errors.New("that name is taken: revoke the old device first")
	ErrTooLate   = errors.New("a removed device can be brought back for 10 minutes only: pair it again")
	ErrNameRule  = errors.New("device name must be 1 to 40 characters: lower-case letters, digits and hyphens only")
)

// ValidName checks a name typed at enrolment: 1 to 40 characters of lower-case letters, digits and hyphens.
func ValidName(name string) error {
	if name == "" || len(name) > 40 {
		return ErrNameRule
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return ErrNameRule
		}
	}
	return nil
}

type record struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Hash    string `json:"hash"`
	Created int64  `json:"created"`
	Revoked bool   `json:"revoked,omitempty"`
	// RevokedAt is when somebody removed it (epoch seconds), for the time it can be undone; 0 on older removals.
	RevokedAt int64 `json:"revokedAt,omitempty"`
	// Seen is when the key last opened the hub (epoch seconds); on disk it may be up to an hour behind.
	Seen int64 `json:"seen,omitempty"`
	// ReadOnly keys open only the GET routes in readOnlyRoutes (a house display, e.g. Home Assistant).
	ReadOnly bool `json:"readOnly,omitempty"`
}

// readOnlyRoutes are the only requests a read-only key may make.
var readOnlyRoutes = map[string]bool{"/v1/routines": true, "/v1/routines/current": true, "/v1/routines/sources": true, "/v1/tv/routine": true, "/v1/live": true}

// ReadOnlyAllows reports whether a read-only key may make request r.
func ReadOnlyAllows(r *http.Request) bool { return r.Method == "GET" && readOnlyRoutes[r.URL.Path] }

type file struct {
	Devices        []record `json:"devices"`
	SharedTokenOff bool     `json:"sharedTokenOff,omitempty"`
}

// Devices is the list of device keys, kept in one small file (mode 0600).
type Devices struct {
	mu   sync.Mutex
	path string
	f    file
	now  func() time.Time // the clock; tests move it
	kept int64            // when Seen last went to disk
	rev  int              // one more with each change to the list
}

// Info is what the hub shows about a device. It never carries the key.
type Info struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Created  int64  `json:"created"`
	Revoked  bool   `json:"revoked"`
	ReadOnly bool   `json:"readOnly"`
	Seen     int64  `json:"seen"`      // epoch seconds, 0 = not yet
	UndoTill int64  `json:"undoUntil"` // epoch seconds: a removal can be undone before this; 0 = it cannot
}

// Open reads the device file at path; a missing file means no devices yet.
func Open(path string) (*Devices, error) {
	d := &Devices{path: path, now: time.Now}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	return d, json.Unmarshal(b, &d.f)
}

// save writes through a temp file so a crash never leaves a half-written list.
func (d *Devices) save() error {
	d.rev++
	b, err := json.MarshalIndent(d.f, "", " ")
	if err != nil {
		return err
	}
	tmp := d.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.path)
}

func hash(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

func random(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Enroll makes a key for a new device. The key is returned once and never stored in clear.
func (d *Devices) Enroll(name string) (id, key string, err error) { return d.enroll(name, false) }

// EnrollReadOnly makes a key that opens only the routes ReadOnlyAllows names.
func (d *Devices) EnrollReadOnly(name string) (id, key string, err error) {
	return d.enroll(name, true)
}

func (d *Devices) enroll(name string, readOnly bool) (id, key string, err error) {
	if name = strings.TrimSpace(name); name == "" || len(name) > 80 {
		return "", "", ErrBadName
	}
	if id, err = random(9); err != nil {
		return "", "", err
	}
	if key, err = random(32); err != nil {
		return "", "", err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range d.f.Devices { // a revoked device frees its name
		if !r.Revoked && r.Name == name {
			return "", "", ErrNameTaken
		}
	}
	d.f.Devices = append(d.f.Devices, record{ID: id, Name: name, Hash: hash(key), Created: d.now().Unix(), ReadOnly: readOnly})
	if err := d.save(); err != nil {
		d.f.Devices = d.f.Devices[:len(d.f.Devices)-1]
		return "", "", err
	}
	return id, key, nil
}

// rekey gives a live device a new key in place: its id, name, person and settings stay, and the old key opens nothing.
// Created moves, so the card about a new device says so.
func (d *Devices) rekey(id string) (key string, err error) {
	if key, err = random(32); err != nil {
		return "", err
	}
	return key, d.change(id, func(r *record) error {
		if r.Revoked {
			return ErrNotFound
		}
		r.Hash, r.Created, r.Seen = hash(key), d.now().Unix(), 0
		return nil
	})
}

// named is the live device with this name.
func (d *Devices) named(name string) (record, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range d.f.Devices {
		if !r.Revoked && r.Name == name {
			return r, true
		}
	}
	return record{}, false
}

// live says whether the device with this id still opens the hub.
func (d *Devices) live(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.ContainsFunc(d.f.Devices, func(r record) bool { return r.ID == id && !r.Revoked })
}

// UndoFor is how long a removed device can be brought back.
const UndoFor = 10 * time.Minute

// Revoke turns a device's key off at once. It can be undone for UndoFor. Revoking twice is harmless.
func (d *Devices) Revoke(id string) error {
	return d.change(id, func(r *record) error {
		if !r.Revoked {
			r.Revoked, r.RevokedAt = true, d.now().Unix()
		}
		return nil
	})
}

// drop turns off a key that was never handed out, so there is nothing to undo.
func (d *Devices) drop(id string) error {
	return d.change(id, func(r *record) error { r.Revoked = true; return nil })
}

// Restore undoes a removal: the same key opens the hub again, for the same person.
func (d *Devices) Restore(id string) error {
	return d.change(id, func(r *record) error {
		if !r.Revoked {
			return nil
		}
		if d.undoTill(*r) == 0 {
			return ErrTooLate
		}
		for _, o := range d.f.Devices {
			if !o.Revoked && o.Name == r.Name {
				return ErrNameTaken
			}
		}
		r.Revoked, r.RevokedAt = false, 0
		return nil
	})
}

// change edits one record and saves; what cannot be saved is put back.
func (d *Devices) change(id string, edit func(*record) error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.f.Devices {
		if d.f.Devices[i].ID != id {
			continue
		}
		was := d.f.Devices[i]
		err := edit(&d.f.Devices[i])
		if err == nil {
			err = d.save()
		}
		if err != nil {
			d.f.Devices[i] = was
		}
		return err
	}
	return ErrNotFound
}

// undoTill is when r's removal becomes final (epoch seconds), or 0 when it is not removed or that has passed.
func (d *Devices) undoTill(r record) int64 {
	till := r.RevokedAt + int64(UndoFor/time.Second)
	if !r.Revoked || r.RevokedAt == 0 || d.now().Unix() >= till {
		return 0
	}
	return till
}

// Check reports whether key belongs to a device that has not been revoked.
func (d *Devices) Check(key string) bool {
	_, ok := d.Who(key)
	return ok
}

// Who returns the id of the device that key belongs to, if that device has not been revoked.
func (d *Devices) Who(key string) (string, bool) {
	r, ok := d.match(key)
	return r.ID, ok
}

// Name returns the name a live key was enrolled as (the device's name, e.g. "pc"), if it has not been revoked.
func (d *Devices) Name(key string) (string, bool) {
	r, ok := d.match(key)
	return r.Name, ok
}

func (d *Devices) match(key string) (record, bool) {
	if key == "" {
		return record{}, false
	}
	h := []byte(hash(key))
	d.mu.Lock()
	defer d.mu.Unlock()
	got := -1
	for i, r := range d.f.Devices { // no early exit: time does not reveal which device matched
		if !r.Revoked && subtle.ConstantTimeCompare(h, []byte(r.Hash)) == 1 {
			got = i
		}
	}
	if got < 0 {
		return record{}, false
	}
	t := d.now().Unix()
	d.f.Devices[got].Seen = t
	if t-d.kept >= 3600 { // "last seen" is worth one small write an hour, not one a request
		d.kept = t
		_ = d.save() // a full disk must not shut a good key out
	}
	return d.f.Devices[got], true
}

// ReadOnly reports whether key belongs to a live read-only device.
func (d *Devices) ReadOnly(key string) bool {
	r, ok := d.match(key)
	return ok && r.ReadOnly
}

// Rev is another number after each change to the list, so a caller sees cheaply that it should look again.
func (d *Devices) Rev() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.rev
}

// List returns every device, revoked ones too, without keys.
func (d *Devices) List() []Info {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Info, 0, len(d.f.Devices))
	for _, r := range d.f.Devices {
		out = append(out, Info{ID: r.ID, Name: r.Name, Created: r.Created, Revoked: r.Revoked, ReadOnly: r.ReadOnly, Seen: r.Seen, UndoTill: d.undoTill(r)})
	}
	return out
}

// SharedTokenOn reports whether the old shared token still opens the hub. It is on until turned off.
func (d *Devices) SharedTokenOn() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.f.SharedTokenOff
}

// SetSharedToken turns the old shared token on or off.
func (d *Devices) SetSharedToken(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	prev := d.f.SharedTokenOff
	d.f.SharedTokenOff = !on
	if err := d.save(); err != nil {
		d.f.SharedTokenOff = prev
		return err
	}
	return nil
}

// Bearer returns the token of an "Authorization: Bearer ..." header, or "".
func Bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return ""
	}
	return strings.TrimPrefix(h, "Bearer ")
}

// IsSetup reports whether the request carries the hub's setup token, the one the owner keeps in a password manager.
func IsSetup(r *http.Request, setup string) bool {
	t := Bearer(r)
	return setup != "" && t != "" && subtle.ConstantTimeCompare([]byte(t), []byte(setup)) == 1
}

// Routes adds the device routes to mux. Enrolling and the shared-token switch need the setup token. Listing, removing
// and undoing follow Caller.manages: a lost phone can be cut off from another device of its person, never by the wall tablet.
func Routes(mux *http.ServeMux, d *Devices, setup string, dir *people.Directory) {
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /v1/devices", func(w http.ResponseWriter, r *http.Request) {
		if !IsSetup(r, setup) {
			http.Error(w, "unauthorized", 401)
			return
		}
		var body struct {
			Name     string `json:"name"`
			ReadOnly bool   `json:"readOnly"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if err := ValidName(body.Name); err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		enroll := d.Enroll
		if body.ReadOnly {
			enroll = d.EnrollReadOnly
		}
		id, key, err := enroll(body.Name)
		if errors.Is(err, ErrNameTaken) {
			http.Error(w, err.Error(), 409)
			return
		}
		if errors.Is(err, ErrBadName) {
			http.Error(w, err.Error(), 400)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, 201, map[string]string{"id": id, "key": key})
	})
	mux.HandleFunc("GET /v1/devices", func(w http.ResponseWriter, r *http.Request) {
		c, ok := whoAsks(r, d, setup, dir)
		if !ok {
			http.Error(w, "unauthorized", 401)
			return
		}
		out := []Info{}
		for _, i := range d.List() {
			if c.manages(i.ID, dir) {
				out = append(out, i)
			}
		}
		writeJSON(w, 200, out)
	})
	// both answer 204; a device the caller may not touch is 403, whether it exists or not.
	change := func(do func(id string) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			c, ok := whoAsks(r, d, setup, dir)
			if !ok {
				http.Error(w, "unauthorized", 401)
				return
			}
			if !c.manages(r.PathValue("id"), dir) {
				http.Error(w, "only your own devices can remove another device", 403)
				return
			}
			if code, err := changed(do(r.PathValue("id"))); err != nil {
				http.Error(w, err.Error(), code)
				return
			}
			w.WriteHeader(204)
		}
	}
	mux.HandleFunc("DELETE /v1/devices/{id}", change(d.Revoke))
	mux.HandleFunc("POST /v1/devices/{id}/restore", change(d.Restore))
	mux.HandleFunc("PUT /v1/devices/shared-token", func(w http.ResponseWriter, r *http.Request) {
		if !IsSetup(r, setup) {
			http.Error(w, "unauthorized", 401)
			return
		}
		var body struct {
			On *bool `json:"on"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil || body.On == nil {
			http.Error(w, "send {\"on\": true} or {\"on\": false}", 400)
			return
		}
		if err := d.SetSharedToken(*body.On); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.WriteHeader(204)
	})
}
