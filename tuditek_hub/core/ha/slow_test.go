package ha

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
)

// slowHA is a Home Assistant whose lamps can be slow: light.slow answers only when let is closed. It switches at once, as a real lamp may.
type slowHA struct {
	mu     sync.Mutex
	state  map[string]string
	calls  []string
	let    chan struct{}
	deaf   bool // takes the call and does nothing
	silent bool // says nothing about states either
}

func (f *slowHA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if id, ok := strings.CutPrefix(r.URL.Path, "/states/"); ok {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.silent {
			http.Error(w, "busy", 503)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"entity_id": id, "state": f.state[id]})
		return
	}
	var b struct {
		EntityID []string `json:"entity_id"`
	}
	json.NewDecoder(r.Body).Decode(&b)
	service := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	slow := false
	f.mu.Lock()
	f.calls = append(f.calls, service+" "+strings.Join(b.EntityID, ","))
	for _, id := range b.EntityID {
		slow = slow || id == "light.slow"
		switch {
		case f.deaf:
		case service == "turn_on", service == "toggle" && f.state[id] != "on":
			f.state[id] = "on"
		default:
			f.state[id] = "off"
		}
	}
	f.mu.Unlock()
	if slow {
		select {
		case <-f.let:
		case <-r.Context().Done():
		}
	}
	w.Write([]byte(`[]`))
}

func (f *slowHA) sent() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "; ")
}

func slowDoor(t *testing.T, patience time.Duration) (*slowHA, func(key, service, id string) (string, time.Duration)) {
	t.Helper()
	f := &slowHA{state: map[string]string{"light.slow": "off", "light.quick": "off"}, let: make(chan struct{})}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := New(srv.URL, "tok")
	c.hc.Timeout = patience
	reg := actions.NewRegistry()
	Register(reg, c)
	d := door(t, reg)
	return f, func(key, service, id string) (string, time.Duration) {
		began := time.Now()
		res, err := http.Post(d.URL+"/v1/actions", "application/json", strings.NewReader(`{"key":"`+key+`","kind":"ha.service","device":"phone","issuedAt":`+
			strconv.FormatInt(time.Now().UnixMilli(), 10)+`,"args":{"domain":"light","service":"`+service+`","entityId":["`+id+`"],"data":{}}}`))
		if err != nil {
			t.Error(err)
			return "", 0
		}
		defer res.Body.Close()
		var got struct{ Status, Detail string }
		json.NewDecoder(res.Body).Decode(&got)
		return got.Status, time.Since(began)
	}
}

// hubserver-013: one lamp that does not answer holds up neither its own tap for long nor anything else.
func TestASlowLampHoldsUpNothing(t *testing.T) {
	f, tap := slowDoor(t, 5*time.Second)
	t.Cleanup(func() {
		select {
		case <-f.let:
		default:
			close(f.let)
		}
	})
	slow := make(chan time.Duration)
	go func() {
		status, took := tap("a", "turn_on", "light.slow")
		if status != "done" {
			t.Errorf("slow lamp: %s", status)
		}
		slow <- took
	}()
	for deadline := time.Now().Add(3 * time.Second); f.sent() == ""; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the slow lamp was never asked")
		}
	}
	if status, took := tap("b", "turn_on", "light.quick"); status != "done" || took > 700*time.Millisecond {
		t.Errorf("the quick lamp: %s after %v", status, took)
	}
	if took := <-slow; took > 2*time.Second {
		t.Errorf("the slow lamp's tap took %v, want about a second", took)
	}
	close(f.let)
	if status, _ := tap("a", "turn_on", "light.slow"); status != "duplicate" {
		t.Errorf("the same tap again: %s", status)
	}
	if got := f.sent(); got != "turn_on light.slow; turn_on light.quick" {
		t.Errorf("sent %s", got)
	}
}

// hubserver-014: a lamp that switched and answered too late did switch, and the same tap sent again leaves it alone.
func TestALateLampIsSwitchedOnce(t *testing.T) {
	for _, service := range []string{"turn_on", "toggle"} {
		f, tap := slowDoor(t, 200*time.Millisecond)
		if status, _ := tap("a", service, "light.slow"); status != "done" {
			t.Errorf("%s: %s, want done: the lamp is on", service, status)
		}
		if status, _ := tap("a", service, "light.slow"); status != "duplicate" {
			t.Errorf("%s again: %s", service, status)
		}
		if f.state["light.slow"] != "on" || f.sent() != "turn_on light.slow" {
			t.Errorf("%s: lamp %s after %s", service, f.state["light.slow"], f.sent())
		}
	}
}

// When nobody can say if it was done, the hub says so, and still never sends the same tap twice.
func TestALampThatNeverAnswersIsUnknown(t *testing.T) {
	f, tap := slowDoor(t, 200*time.Millisecond)
	f.deaf = true
	if status, _ := tap("a", "turn_on", "light.slow"); status != "unknown" {
		t.Errorf("still off: %s", status)
	}
	f.silent = true
	if status, _ := tap("b", "turn_on", "light.slow"); status != "unknown" {
		t.Errorf("no state: %s", status)
	}
	if status, _ := tap("b", "turn_on", "light.slow"); status != "duplicate" {
		t.Errorf("again: %s", status)
	}
	was := f.sent()
	if status, _ := tap("c", "toggle", "light.quick"); status != "refused" || f.sent() != was {
		t.Errorf("a toggle of a lamp that does not say if it is on: %s, sent %s", status, f.sent())
	}
}

func TestToggleSendsEachLampTheOther(t *testing.T) {
	f, _ := slowDoor(t, time.Second)
	f.state = map[string]string{"light.a": "on", "light.b": "off"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	if err := New(srv.URL, "tok").toggle("light", []string{"light.a", "light.b"}, json.RawMessage(`{"brightness":9,"transition":1}`)); err != nil {
		t.Fatal(err)
	}
	if got := f.sent(); got != "turn_on light.b; turn_off light.a" {
		t.Errorf("sent %s", got)
	}
}
