package auth_test

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
)

const pairSetup = "setup-test-token"

type pairHub struct {
	d   *auth.Devices
	pp  *people.Directory
	p   *auth.Pairing
	h   http.Handler
	now time.Time
	dir string
}

// newPairHub wires pairing the way cmd/hub does: the claim before sync's guard, the owner calls behind it.
func newPairHub(t *testing.T) *pairHub {
	t.Helper()
	dir := t.TempDir()
	d, err := auth.Open(filepath.Join(dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.OpenStore(filepath.Join(dir, "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	pp, err := people.Open(filepath.Join(dir, "people.json"))
	if err != nil {
		t.Fatal(err)
	}
	ph := &pairHub{d: d, pp: pp, now: time.Unix(1_800_000_000, 0), dir: dir}
	ph.p = auth.NewPairing(d, pp, []string{"http://home.example:8097"})
	ph.p.Now = func() time.Time { return ph.now }
	mux := http.NewServeMux()
	ph.p.Routes(mux)
	auth.Routes(mux, d, pairSetup, pp)
	ph.h = ph.p.Wrap(sync.Routes(mux, s, pairSetup, "", d, pp))
	return ph
}

func (ph *pairHub) do(method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	ph.h.ServeHTTP(w, r)
	return w
}

type made struct {
	ID        string       `json:"id"`
	ExpiresAt int64        `json:"expiresAt"`
	Payload   auth.Payload `json:"payload"`
}

func (ph *pairHub) make(t *testing.T) made {
	t.Helper()
	w := ph.do("POST", "/v1/pair/code", pairSetup, "")
	if w.Code != 201 {
		t.Fatalf("make code: %d %s", w.Code, w.Body)
	}
	var m made
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (ph *pairHub) claim(code, name string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(map[string]string{"code": code, "name": name})
	return ph.do("POST", "/v1/pair/claim", "", string(b))
}

// The shared lifecycle cases, run against the real code and routes.
func TestPairContractCases(t *testing.T) {
	raw, err := os.ReadFile("../../contract/pair/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Lifecycle []struct {
			Name  string `json:"name"`
			Steps []struct {
				At     int64  `json:"at"`
				Do     string `json:"do"`
				As     string `json:"as"`
				Code   string `json:"code"`
				Device string `json:"device"`
				Expect any    `json:"expect"`
			} `json:"steps"`
		} `json:"lifecycle"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	for _, lc := range c.Lifecycle {
		t.Run(lc.Name, func(t *testing.T) {
			ph := newPairHub(t)
			start := ph.now
			codes := map[string]made{}
			for _, s := range lc.Steps {
				ph.now = start.Add(time.Duration(s.At) * time.Second)
				switch s.Do {
				case "enroll":
					if _, _, err := ph.d.Enroll(s.Device); err != nil {
						t.Fatal(err)
					}
				case "make":
					codes[s.As] = ph.make(t)
				case "status":
					w := ph.do("GET", "/v1/pair/code/"+codes[s.Code].ID, pairSetup, "")
					var st struct{ State string }
					json.Unmarshal(w.Body.Bytes(), &st)
					if st.State != s.Expect {
						t.Fatalf("status %s at %d: %q, want %v", s.Code, s.At, st.State, s.Expect)
					}
				case "claim":
					code := s.Code // a label that was never made is sent as it is (a wrong code)
					if m, ok := codes[s.Code]; ok {
						code = m.Payload.Code
					}
					if w := ph.claim(code, s.Device); float64(w.Code) != s.Expect {
						t.Fatalf("claim %s as %s at %d: %d %s, want %v", s.Code, s.Device, s.At, w.Code, w.Body, s.Expect)
					}
				default:
					t.Fatalf("unknown step %q", s.Do)
				}
			}
		})
	}
}

func TestPairPayloadAndOwnerOnly(t *testing.T) {
	ph := newPairHub(t)
	m := ph.make(t)
	if m.Payload.V != 1 || len(m.Payload.Code) != 22 || m.ExpiresAt != ph.now.Add(5*time.Minute).UnixMilli() {
		t.Fatalf("payload: %+v", m)
	}
	// Home first, then the address the page was opened on (httptest's example.com).
	if strings.Join(m.Payload.Hubs, " ") != "http://home.example:8097 http://example.com" {
		t.Fatalf("hubs: %v", m.Payload.Hubs)
	}
	if strings.Contains(m.Payload.Code, pairSetup) || strings.Contains(strings.Join(m.Payload.Hubs, ""), pairSetup) {
		t.Fatal("the setup token is in the QR")
	}
	if w := ph.do("POST", "/v1/pair/code", "", ""); w.Code != 401 {
		t.Fatalf("no sign-in: %d", w.Code)
	}
	_, key, _ := ph.d.Enroll("phone")
	if w := ph.do("POST", "/v1/pair/code", key, ""); w.Code != 403 {
		t.Fatalf("a device key made a code: %d", w.Code)
	}
	if w := ph.do("GET", "/v1/pair/code/"+m.ID, key, ""); w.Code != 403 {
		t.Fatalf("a device key read a code: %d", w.Code)
	}
}

func TestPairedKeyIsItsOwnDeviceAndCanBeRevoked(t *testing.T) {
	ph := newPairHub(t)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	m := ph.make(t)
	w := ph.claim(m.Payload.Code, "tablet")
	if w.Code != 201 {
		t.Fatalf("claim: %d %s", w.Code, w.Body)
	}
	var got struct{ ID, Key string }
	json.Unmarshal(w.Body.Bytes(), &got)
	if who, ok := ph.d.Who(got.Key); !ok || who != got.ID {
		t.Fatalf("key is not the tablet's: %q %v", who, ok)
	}
	if n, _ := ph.d.Name(got.Key); n != "tablet" {
		t.Fatalf("name %q", n)
	}
	if w := ph.do("GET", "/v1/changes?since=0", got.Key, ""); w.Code != 200 {
		t.Fatalf("paired key on /v1/changes: %d", w.Code)
	}
	if w := ph.do("GET", "/v1/pair/code/"+m.ID, pairSetup, ""); !strings.Contains(w.Body.String(), `"device":"tablet"`) {
		t.Fatalf("the page does not see who paired: %s", w.Body)
	}
	if w := ph.do("DELETE", "/v1/devices/"+got.ID, pairSetup, ""); w.Code != 204 {
		t.Fatalf("revoke: %d", w.Code)
	}
	if w := ph.do("GET", "/v1/changes?since=0", got.Key, ""); w.Code != 401 {
		t.Fatalf("revoked key still opens /v1/changes: %d", w.Code)
	}
	if w := ph.claim(m.Payload.Code, "tablet-2"); w.Code != 401 || strings.Contains(w.Body.String(), m.Payload.Code) {
		t.Fatalf("spent code: %d %s", w.Code, w.Body)
	}
	if strings.Contains(logs.String(), m.Payload.Code) {
		t.Fatal("a pairing code reached the log")
	}
	raw, _ := os.ReadFile(filepath.Join(ph.dir, "devices.json")) // codes are never written down
	if bytes.Contains(raw, []byte(m.Payload.Code)) {
		t.Fatal("a pairing code reached the disk")
	}
}

func (ph *pairHub) makeFor(t *testing.T, token, body string) made {
	t.Helper()
	w := ph.do("POST", "/v1/pair/code", token, body)
	if w.Code != 201 {
		t.Fatalf("make code (%s): %d %s", body, w.Code, w.Body)
	}
	var m made
	json.Unmarshal(w.Body.Bytes(), &m)
	return m
}

func (ph *pairHub) claimKey(t *testing.T, code, name string) (id, key string) {
	t.Helper()
	w := ph.claim(code, name)
	if w.Code != 201 {
		t.Fatalf("claim %s: %d %s", name, w.Code, w.Body)
	}
	var got struct{ ID, Key string }
	json.Unmarshal(w.Body.Bytes(), &got)
	return got.ID, got.Key
}

// BCX6h: a code says whose device it makes, and the claim links it in the same step.
func TestPairCodeLinksDeviceToPerson(t *testing.T) {
	ph := newPairHub(t)
	ana, _ := ph.pp.Enroll("Ana", "")

	// The owner picks a person.
	phone, phoneKey := ph.claimKey(t, ph.makeFor(t, pairSetup, `{"person":"`+ana.ID+`"}`).Payload.Code, "ana-phone")
	if p, ok := ph.pp.ByDevice(phone); !ok || p.ID != ana.ID {
		t.Fatal("a claimed person code must link the phone to its person")
	}
	// The owner types a new name.
	m := ph.makeFor(t, pairSetup, `{"name":"Ben"}`)
	benDev, _ := ph.claimKey(t, m.Payload.Code, "ben-phone")
	if p, ok := ph.pp.ByDevice(benDev); !ok || p.Name != "Ben" {
		t.Fatal("a new name must become a person who owns the device")
	}
	// House: no body, as before BCX6h.
	tablet, _ := ph.claimKey(t, ph.make(t).Payload.Code, "wall-tablet")
	if _, ok := ph.pp.ByDevice(tablet); ok {
		t.Fatal("a House code must link nobody")
	}
	// A person's own device makes a code that is theirs, whatever the body says.
	wm := ph.makeFor(t, phoneKey, `{"person":"someone-else"}`)
	if st := ph.do("GET", "/v1/pair/code/"+wm.ID, phoneKey, ""); !strings.Contains(st.Body.String(), `"state":"waiting"`) {
		t.Fatalf("the person cannot follow their own code: %s", st.Body)
	}
	if st := ph.do("GET", "/v1/pair/code/"+m.ID, phoneKey, ""); !strings.Contains(st.Body.String(), `"state":"gone"`) {
		t.Fatalf("a person reads someone else's code: %s", st.Body)
	}
	watch, _ := ph.claimKey(t, wm.Payload.Code, "ana-watch")
	if p, _ := ph.pp.ByDevice(watch); p.ID != ana.ID {
		t.Fatal("a code from Ana's phone must make Ana's device")
	}
	// Unknown people and bad names are refused before any code exists.
	if w := ph.do("POST", "/v1/pair/code", pairSetup, `{"person":"nobody"}`); w.Code != 404 {
		t.Fatalf("unknown person: %d", w.Code)
	}
	if w := ph.do("POST", "/v1/pair/code", pairSetup, `{"name":"   "}`); w.Code != 422 {
		t.Fatalf("blank name: %d", w.Code)
	}
}

// A link that cannot be saved leaves the code unspent and no live half-paired key.
func TestPairFailedLinkLeavesCodeUnspent(t *testing.T) {
	ph := newPairHub(t)
	ana, _ := ph.pp.Enroll("Ana", "")
	m := ph.makeFor(t, pairSetup, `{"person":"`+ana.ID+`"}`)
	peopleFile := filepath.Join(ph.dir, "people.json")
	os.Remove(peopleFile)
	if err := os.Mkdir(peopleFile+".tmp", 0o700); err != nil { // the save's temp file cannot be written
		t.Fatal(err)
	}
	if w := ph.claim(m.Payload.Code, "ana-phone"); w.Code != 500 {
		t.Fatalf("claim with a broken people file: %d %s", w.Code, w.Body)
	}
	for _, d := range ph.d.List() {
		if !d.Revoked {
			t.Fatalf("a half-paired device stays live: %+v", d)
		}
	}
	os.Remove(peopleFile + ".tmp")
	id, _ := ph.claimKey(t, m.Payload.Code, "ana-phone") // same code, same name: both were left free
	if p, ok := ph.pp.ByDevice(id); !ok || p.ID != ana.ID {
		t.Fatal("the retry must link the phone")
	}
}

// Devices paired before BCX6h get "Belongs to" on the pair page: the owner sets anyone or the house; a person can
// only give their own device to the house; the house's devices and read-only keys cannot pair at all.
func TestBelongsTo(t *testing.T) {
	ph := newPairHub(t)
	ana, _ := ph.pp.Enroll("Ana", "")
	ben, _ := ph.pp.Enroll("Ben", "")
	old, oldKey, _ := ph.d.Enroll("bc-phone") // paired before the fix: nobody's
	tab, tabKey, _ := ph.d.Enroll("wall-tablet")
	_, roKey, _ := ph.d.EnrollReadOnly("ha-display")

	var list struct {
		Owner   bool
		People  []auth.PairPerson
		Devices []auth.PairDevice
	}
	json.Unmarshal(ph.do("GET", "/v1/pair/devices", pairSetup, "").Body.Bytes(), &list)
	if !list.Owner || len(list.People) != 2 || len(list.Devices) != 3 || list.Devices[0].Person != "" {
		t.Fatalf("owner list: %+v", list)
	}
	for _, k := range []string{oldKey, tabKey, roKey} {
		if w := ph.do("GET", "/v1/pair/devices", k, ""); w.Code != 403 {
			t.Fatalf("a device with no person reads the list: %d", w.Code)
		}
	}
	if w := ph.do("PUT", "/v1/pair/devices/"+old, pairSetup, `{"person":"`+ana.ID+`"}`); w.Code != 204 {
		t.Fatalf("owner links: %d %s", w.Code, w.Body)
	}
	if p, _ := ph.pp.ByDevice(old); p.ID != ana.ID {
		t.Fatal("bc-phone must be Ana's now")
	}
	list.Devices = nil
	json.Unmarshal(ph.do("GET", "/v1/pair/devices", oldKey, "").Body.Bytes(), &list)
	if list.Owner || len(list.Devices) != 1 || list.Devices[0].ID != old || len(list.People) != 1 {
		t.Fatalf("Ana sees more than her own: %+v", list)
	}
	if w := ph.do("PUT", "/v1/pair/devices/"+tab, oldKey, `{"person":"`+ana.ID+`"}`); w.Code != 404 {
		t.Fatalf("a person takes the house's tablet: %d", w.Code)
	}
	if w := ph.do("PUT", "/v1/pair/devices/"+old, oldKey, `{"person":"`+ben.ID+`"}`); w.Code != 403 {
		t.Fatalf("a person gives their device to someone else: %d", w.Code)
	}
	if w := ph.do("PUT", "/v1/pair/devices/"+old, oldKey, `{"person":""}`); w.Code != 204 {
		t.Fatalf("a person gives their device to the house: %d", w.Code)
	}
	if _, ok := ph.pp.ByDevice(old); ok {
		t.Fatal("House must remove the person at once")
	}
	if w := ph.do("GET", "/v1/pair/devices", oldKey, ""); w.Code != 403 {
		t.Fatalf("a House device still pairs: %d", w.Code)
	}
	if w := ph.do("PUT", "/v1/pair/devices/nope", pairSetup, `{}`); w.Code != 404 {
		t.Fatalf("unknown device: %d", w.Code)
	}
	ph.d.Revoke(tab)
	if w := ph.do("PUT", "/v1/pair/devices/"+tab, pairSetup, `{"person":"`+ben.ID+`"}`); w.Code != 404 {
		t.Fatalf("a revoked device was linked: %d", w.Code)
	}
}
