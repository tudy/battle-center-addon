// Package people maps each device key to one person and decides which items that person may see.
// Items carry an owner and a shared flag; House mode (tablet, TV) shows shared items only until a PIN unlocks it.
package people

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"
)

var (
	ErrNotFound = errors.New("no such person")
	ErrBadName  = errors.New("name must be 1 to 80 characters")
	ErrDevice   = errors.New("a device belongs to one person")
	ErrBadPIN   = errors.New("PIN must be 4 to 8 digits")
	ErrNoOwner  = errors.New("an item needs an owner")
)

// Person is one signed-in member of the household. DeviceID is the device key this person signs in with.
type Person struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	DeviceID string `json:"deviceId"`
	Created  int64  `json:"created"`
}

// Item is what visibility depends on: who owns it and whether the household shares it.
type Item struct {
	Owner  string
	Shared bool
}

// ValidItem rejects an item with no owner, so every item can be shown to someone.
func ValidItem(it Item) error {
	if strings.TrimSpace(it.Owner) == "" {
		return ErrNoOwner
	}
	return nil
}

// Visible reports whether viewer may see it. Shared items are for everyone. Private items are for their owner,
// and in House mode they stay hidden until the PIN has unlocked the screen.
func Visible(viewer string, house, unlocked bool, it Item) bool {
	if it.Shared {
		return true
	}
	if house && !unlocked {
		return false
	}
	return viewer != "" && it.Owner == viewer
}

// House is the PIN that unlocks private items on a shared screen. Only a salted SHA-256 is kept.
type House struct {
	Salt string `json:"salt,omitempty"`
	Hash string `json:"hash,omitempty"`
}

func pinHash(salt, pin string) string {
	h := sha256.Sum256([]byte(salt + ":" + pin))
	return hex.EncodeToString(h[:])
}

// SetPIN sets a new 4 to 8 digit PIN.
func (h *House) SetPIN(pin string) error {
	if len(pin) < 4 || len(pin) > 8 || strings.Trim(pin, "0123456789") != "" {
		return ErrBadPIN
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	h.Salt = hex.EncodeToString(b)
	h.Hash = pinHash(h.Salt, pin)
	return nil
}

// Unlock reports whether pin is the House PIN. With no PIN set, nothing unlocks.
func (h House) Unlock(pin string) bool {
	if h.Hash == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(pinHash(h.Salt, pin)), []byte(h.Hash)) == 1
}

type file struct {
	People []Person `json:"people"`
	House  House    `json:"house"`
}

// Directory holds the people, kept in one small file (mode 0600).
type Directory struct {
	mu   sync.Mutex
	path string
	f    file
}

// Open reads the people file at path; a missing file means nobody yet.
func Open(path string) (*Directory, error) {
	d := &Directory{path: path}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	return d, json.Unmarshal(b, &d.f)
}

func (d *Directory) save() error {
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

// Enroll adds a person for a device key. A device key belongs to one person only.
func (d *Directory) Enroll(name, deviceID string) (Person, error) {
	if name = strings.TrimSpace(name); name == "" || len(name) > 80 {
		return Person{}, ErrBadName
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, p := range d.f.People {
		if p.DeviceID == deviceID {
			return Person{}, ErrDevice
		}
	}
	b := make([]byte, 9)
	if _, err := rand.Read(b); err != nil {
		return Person{}, err
	}
	p := Person{ID: hex.EncodeToString(b), Name: name, DeviceID: deviceID, Created: time.Now().Unix()}
	d.f.People = append(d.f.People, p)
	if err := d.save(); err != nil {
		d.f.People = d.f.People[:len(d.f.People)-1]
		return Person{}, err
	}
	return p, nil
}

// ByDevice returns the person who signs in with this device key.
func (d *Directory) ByDevice(deviceID string) (Person, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if deviceID == "" {
		return Person{}, false
	}
	for _, p := range d.f.People {
		if p.DeviceID == deviceID {
			return p, true
		}
	}
	return Person{}, false
}

// List returns every person.
func (d *Directory) List() []Person {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Person(nil), d.f.People...)
}

// SetHousePIN stores a new House PIN.
func (d *Directory) SetHousePIN(pin string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	prev := d.f.House
	var h House
	if err := h.SetPIN(pin); err != nil {
		return err
	}
	d.f.House = h
	if err := d.save(); err != nil {
		d.f.House = prev
		return err
	}
	return nil
}

// UnlockHouse reports whether pin unlocks private items on House screens.
func (d *Directory) UnlockHouse(pin string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.f.House.Unlock(pin)
}
