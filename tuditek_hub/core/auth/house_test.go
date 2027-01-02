package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/crypt"
	"github.com/tudy/tuditek-hub/core/ha/hatest"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
	hubsync "github.com/tudy/tuditek-hub/core/sync"
)

type houseRig struct {
	t    *testing.T
	ha   *hatest.Keys
	s    *store.Store
	d    *auth.Devices
	dir  *people.Directory
	keys *auth.HouseKeys
	h    http.Handler
	seal []byte
	db   string
}

func newHouseRig(t *testing.T) *houseRig {
	t.Helper()
	tmp := t.TempDir()
	r := &houseRig{t: t, ha: hatest.Serve(t), db: filepath.Join(tmp, "s.db")}
	var err error
	if r.s, err = store.OpenStore(r.db); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.s.Close() })
	r.d, _ = auth.Open(filepath.Join(tmp, "d.json"))
	r.dir, _ = people.Open(filepath.Join(tmp, "p.json"))
	r.seal, _ = crypt.NewKey()
	r.keys = auth.NewHouseKeys(r.s, r.seal, r.ha.URL, r.d, r.dir)
	mux := http.NewServeMux()
	auth.Routes(mux, r.d, "setup", r.dir)
	p := auth.NewPairing(r.d, r.dir, []string{"http://home.example:8097", "http://hub.example.ts.net:8097"})
	p.House = r.keys
	p.Routes(mux)
	r.h = p.Wrap(hubsync.Routes(mux, r.s, "setup", r.ha.URL, r.d, r.dir))
	return r
}

func (r *houseRig) call(key, method, path, body string) (int, map[string]any) {
	r.t.Helper()
	q := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		q.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, q)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// scan makes a code as by and claims it.
func (r *houseRig) scan(by, whose, claim string) (int, map[string]any) {
	r.t.Helper()
	code, made := r.call(by, "POST", "/v1/pair/code", whose)
	if code != 201 {
		r.t.Fatalf("code: %d", code)
	}
	secret := made["payload"].(map[string]any)["code"].(string)
	return r.call("", "POST", "/v1/pair/claim", `{"code":"`+secret+`",`+claim+`}`)
}

func TestOneScanBringsTheHouse(t *testing.T) {
	r := newHouseRig(t)
	owner, _ := r.dir.Enroll("Owner", "")
	ash, _ := r.dir.Enroll("Ash", "")
	house := func(m map[string]any) map[string]any { return m["house"].(map[string]any) }

	// Off: both addresses come, no key.
	code, got := r.scan("setup", `{"person":"`+owner.ID+`"}`, `"name":"s25","as":"phone"`)
	if code != 201 || fmt.Sprint(got["hubs"]) != "[http://home.example:8097 http://hub.example.ts.net:8097 http://example.com]" {
		t.Fatalf("hubs: %d %v", code, got["hubs"])
	}
	if h := house(got); h["key"] != "" || h["why"] != "off" || !strings.HasPrefix(fmt.Sprint(h["addresses"]), "[http://home.example:8123 http://hub.example.ts.net:8123 ") {
		t.Errorf("off: %v", h)
	}
	phone := got["key"].(string)

	// Only Home Assistant's owner switches it on, with their own sign-in.
	for who, want := range map[string]int{"setup": 403, phone: 403} {
		if code, _ := r.call(who, "PUT", "/v1/pair/house", `{"on":true}`); code != want {
			t.Errorf("switched on by %q: %d", who[:5], code)
		}
	}
	if len(r.ha.Lives()) != 0 {
		t.Fatalf("a key was made before the switch: %v", r.ha.Lives())
	}
	if code, got := r.call(hatest.SignIn, "PUT", "/v1/pair/house", `{"on":true}`); code != 200 || got["on"] != true || got["person"] != owner.ID {
		t.Fatalf("on: %d %v", code, got)
	}

	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	// A phone from before asks for it; asking again replaces its key.
	var key string
	for range 2 {
		code, h := r.call(phone, "POST", "/v1/pair/house", "")
		if code != 200 || h["key"] == "" || h["key"] == nil || h["why"] != nil {
			t.Fatalf("the phone's key: %d %v", code, h)
		}
		key = h["key"].(string)
	}
	if n := len(r.ha.Lives()); n != 2 {
		t.Errorf("the hub's key and the phone's: %v", r.ha.Lives())
	}
	for whose, why := range map[string]string{`{}`: "house", `{"person":"` + ash.ID + `"}`: "person"} {
		if _, got := r.scan("setup", whose, `"name":"`+why+`"`); house(got)["key"] != "" || house(got)["why"] != why {
			t.Errorf("%s: %v", why, house(got))
		}
	}

	// Nothing of it lies open: not in the data file, not in the log.
	for _, f := range []string{r.db, r.db + "-wal"} {
		b, _ := os.ReadFile(f)
		for _, secret := range []string{key, hatest.KeyOf("number-1"), hatest.SignIn} {
			if bytes.Contains(b, []byte(secret)) {
				t.Errorf("%s holds a key in the clear", filepath.Base(f))
			}
		}
	}

	// Home Assistant away: pairing goes on without it.
	r.ha.SetDown(true)
	if code, got := r.scan("setup", `{"person":"`+owner.ID+`"}`, `"name":"laptop"`); code != 201 || house(got)["why"] != "away" {
		t.Errorf("away: %d %v", code, got)
	}
	r.ha.SetDown(false)
	if strings.Contains(logged.String(), key) || strings.Contains(logged.String(), hatest.KeyOf("number-1")) || strings.Contains(logged.String(), hatest.SignIn) {
		t.Error("a key is in the log")
	}

	// After a restart it is still on.
	if on, who := auth.NewHouseKeys(r.s, r.seal, r.ha.URL, r.d, r.dir).Status(); !on || who != owner.ID {
		t.Error("a restart forgot it")
	}
	// A device that is somebody else's now loses the key at the next sweep.
	id, _ := r.d.Who(phone)
	r.keys.Sweep(context.Background())
	if n := len(r.ha.Lives()); n != 2 {
		t.Errorf("nothing to sweep: %v", r.ha.Lives())
	}
	_ = r.dir.Link(ash.ID, id)
	r.keys.Sweep(context.Background())
	if n := len(r.ha.Lives()); n != 1 {
		t.Errorf("another person's: %v", r.ha.Lives())
	}
	// Off removes everything the hub made.
	_ = r.dir.Link(owner.ID, id)
	r.call(phone, "POST", "/v1/pair/house", "")
	if code, got := r.call("setup", "PUT", "/v1/pair/house", `{"on":false}`); code != 200 || got["on"] != false {
		t.Errorf("off: %d %v", code, got)
	}
	if n := r.ha.Lives(); len(n) != 0 {
		t.Errorf("left behind: %v", n)
	}
}

func TestTheSamePhoneAgain(t *testing.T) {
	r := newHouseRig(t)
	owner, _ := r.dir.Enroll("Owner", "")
	ash, _ := r.dir.Enroll("Ash", "")
	mine := `{"person":"` + owner.ID + `"}`
	r.call(hatest.SignIn, "PUT", "/v1/pair/house", `{"on":true}`)
	_, first := r.scan("setup", mine, `"name":"s25"`)
	_, other := r.scan("setup", `{"person":"`+ash.ID+`"}`, `"name":"ash"`)
	if code, _ := r.scan("setup", mine, `"name":"s25"`); code != 409 {
		t.Errorf("a taken name asks first: %d", code)
	}
	// Ash made the code: the owner's phone is not theirs to replace.
	if code, _ := r.scan(other["key"].(string), "", `"name":"s25","again":true`); code != 409 {
		t.Errorf("not a device its maker may remove: %d", code)
	}
	if code, _ := r.call(first["key"].(string), "GET", "/v1/devices", ""); code != 200 {
		t.Errorf("the phone's key still works: %d", code)
	}
	if _, _, err := r.d.EnrollReadOnly("panel"); err != nil {
		t.Fatal(err)
	}
	if code, _ := r.scan("setup", mine, `"name":"panel","again":true`); code != 409 {
		t.Errorf("a read-only key never becomes a full one: %d", code)
	}
	code, again := r.scan("setup", `{}`, `"name":"s25","again":true`)
	if code != 201 || again["id"] != first["id"] || again["key"] == first["key"] {
		t.Fatalf("again: %d", code)
	}
	if p, _ := r.dir.ByDevice(first["id"].(string)); p.ID != owner.ID {
		t.Error("it keeps its person")
	}
	if code, _ := r.call(first["key"].(string), "GET", "/v1/devices", ""); code != 401 {
		t.Errorf("the old key: %d", code)
	}
	if code, _ := r.call(again["key"].(string), "GET", "/v1/devices", ""); code != 200 {
		t.Errorf("the new key: %d", code)
	}
	n := 0
	for _, x := range r.ha.Lives() {
		if x == "s25" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("one key for the phone in Home Assistant, the old one gone at once: %v", r.ha.Lives())
	}
}

// A removed device keeps its key in Home Assistant while the removal can be undone.
func TestARemovedDeviceLosesTheHouseAfterUndo(t *testing.T) {
	r := newHouseRig(t)
	owner, _ := r.dir.Enroll("Owner", "")
	r.call(hatest.SignIn, "PUT", "/v1/pair/house", `{"on":true}`)
	_, got := r.scan("setup", `{"person":"`+owner.ID+`"}`, `"name":"s25"`)
	_ = r.d.Revoke(got["id"].(string))
	r.keys.Sweep(context.Background())
	if len(r.ha.Lives()) != 2 {
		t.Errorf("Undo still works: %v", r.ha.Lives())
	}
	r.d.SetNow(func() time.Time { return time.Now().Add(auth.UndoFor + time.Second) })
	r.keys.Sweep(context.Background())
	if n := r.ha.Lives(); len(n) != 1 || n[0] != "Pairing" {
		t.Errorf("gone for good: %v", n)
	}
}
