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
	"strings"
	"sync"
	"time"
)

var (
	ErrNotFound  = errors.New("no such device")
	ErrBadName   = errors.New("device name must be 1 to 80 characters")
	ErrNameTaken = errors.New("that name is taken: revoke the old device first")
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
	// ReadOnly keys open only the GET routes in readOnlyRoutes (a house display, e.g. Home Assistant).
	ReadOnly bool `json:"readOnly,omitempty"`
}

// readOnlyRoutes are the only requests a read-only key may make.
var readOnlyRoutes = map[string]bool{"/v1/routines": true, "/v1/routines/current": true, "/v1/routines/sources": true, "/v1/tv/routine": true}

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
}

// Info is what the hub shows about a device. It never carries the key.
type Info struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Created  int64  `json:"created"`
	Revoked  bool   `json:"revoked"`
	ReadOnly bool   `json:"readOnly"`
}

// Open reads the device file at path; a missing file means no devices yet.
func Open(path string) (*Devices, error) {
	d := &Devices{path: path}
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
	d.f.Devices = append(d.f.Devices, record{ID: id, Name: name, Hash: hash(key), Created: time.Now().Unix(), ReadOnly: readOnly})
	if err := d.save(); err != nil {
		d.f.Devices = d.f.Devices[:len(d.f.Devices)-1]
		return "", "", err
	}
	return id, key, nil
}

// Revoke turns a device's key off at once. Revoking twice is harmless.
func (d *Devices) Revoke(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.f.Devices {
		if d.f.Devices[i].ID != id {
			continue
		}
		d.f.Devices[i].Revoked = true
		if err := d.save(); err != nil {
			d.f.Devices[i].Revoked = false
			return err
		}
		return nil
	}
	return ErrNotFound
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
	var got record
	ok := false
	for _, r := range d.f.Devices { // no early exit: time does not reveal which device matched
		if !r.Revoked && subtle.ConstantTimeCompare(h, []byte(r.Hash)) == 1 {
			got, ok = r, true
		}
	}
	return got, ok
}

// ReadOnly reports whether key belongs to a live read-only device.
func (d *Devices) ReadOnly(key string) bool {
	r, ok := d.match(key)
	return ok && r.ReadOnly
}

// List returns every device, revoked ones too, without keys.
func (d *Devices) List() []Info {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Info, 0, len(d.f.Devices))
	for _, r := range d.f.Devices {
		out = append(out, Info{ID: r.ID, Name: r.Name, Created: r.Created, Revoked: r.Revoked, ReadOnly: r.ReadOnly})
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

// Routes adds the device routes to mux. Enrolling and the shared-token switch need the setup token;
// listing and revoking accept the setup token or any live device key, so a lost phone can be cut off from another device.
func Routes(mux *http.ServeMux, d *Devices, setup string) {
	known := func(r *http.Request) bool { return IsSetup(r, setup) || d.Check(Bearer(r)) }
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
		if !known(r) {
			http.Error(w, "unauthorized", 401)
			return
		}
		writeJSON(w, 200, d.List())
	})
	mux.HandleFunc("DELETE /v1/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !known(r) {
			http.Error(w, "unauthorized", 401)
			return
		}
		switch err := d.Revoke(r.PathValue("id")); {
		case errors.Is(err, ErrNotFound):
			http.Error(w, err.Error(), 404)
		case err != nil:
			http.Error(w, err.Error(), 500)
		default:
			w.WriteHeader(204)
		}
	})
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
