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
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
)

const pairSetup = "setup-test-token"

type pairHub struct {
	d   *auth.Devices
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
	ph := &pairHub{d: d, now: time.Unix(1_800_000_000, 0), dir: dir}
	ph.p = auth.NewPairing(d, []string{"http://home.example:8097"})
	ph.p.Now = func() time.Time { return ph.now }
	mux := http.NewServeMux()
	ph.p.Routes(mux)
	auth.Routes(mux, d, pairSetup)
	ph.h = ph.p.Wrap(sync.Routes(mux, s, pairSetup, "", d, nil))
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
