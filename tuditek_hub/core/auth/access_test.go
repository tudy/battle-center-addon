package auth_test

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/cards"
)

type listed struct {
	ID, Name, Person string
	ReadOnly         bool
	Created, Seen    int64
	UndoUntil        int64
}

type home struct {
	*pairHub
	ids, keys map[string]string
}

// newHome is a home with one person, their phone, the TV, the wall tablet and a read-only display.
func newHome(t *testing.T) *home {
	t.Helper()
	ph := newPairHub(t)
	ph.d.SetNow(func() time.Time { return ph.now })
	mux := http.NewServeMux()
	mux.Handle("/", auth.Undo(ph.d, pairSetup, ph.pp, ph.h))
	ph.h = mux
	h := &home{ph, map[string]string{}, map[string]string{}}
	for _, n := range []string{"phone", "tv", "tablet"} {
		h.pair(t, n)
	}
	id, key, err := ph.d.EnrollReadOnly("display")
	if err != nil {
		t.Fatal(err)
	}
	h.ids["display"], h.keys["display"] = id, key
	if _, err := ph.pp.Enroll("Test person", h.ids["phone"]); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *home) pair(t *testing.T, name string) {
	t.Helper()
	id, key, err := h.d.Enroll(name)
	if err != nil {
		t.Fatal(err)
	}
	h.ids[name], h.keys[name] = id, key
}

func (h *home) want(t *testing.T, code int, method, path, as string) {
	t.Helper()
	key := h.keys[as]
	if as == "owner" {
		key = pairSetup
	}
	if w := h.do(method, path, key, ""); w.Code != code {
		t.Errorf("%s %s as %s: %d, want %d: %s", method, path, as, w.Code, code, w.Body)
	}
}

func (h *home) sees(t *testing.T, as string) string {
	t.Helper()
	w := h.do("GET", "/v1/devices", h.keys[as], "")
	var ds []listed
	if err := json.Unmarshal(w.Body.Bytes(), &ds); err != nil {
		t.Fatal(w.Code, w.Body, err)
	}
	out := []string{}
	for _, d := range ds {
		out = append(out, d.Name)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// 015: the wall tablet, the TV or a stolen house device cannot cut anybody else off; the one person can.
func TestWhoMayRemoveADevice(t *testing.T) {
	h := newHome(t)
	for _, house := range []string{"tv", "tablet"} {
		for _, other := range []string{"phone", "display"} {
			h.want(t, 403, "DELETE", "/v1/devices/"+h.ids[other], house)
			h.want(t, 403, "POST", "/v1/devices/"+h.ids[other]+"/restore", house)
		}
		h.want(t, 403, "DELETE", "/v1/devices/nobody", house) // it does not learn which ids exist
		if got := h.sees(t, house); got != house {
			t.Errorf("%s sees %q", house, got)
		}
	}
	h.want(t, 403, "DELETE", "/v1/devices/"+h.ids["phone"], "display")
	if got := h.sees(t, "phone"); got != "display phone tablet tv" {
		t.Errorf("the one person's phone sees %q", got)
	}
	h.want(t, 204, "DELETE", "/v1/devices/"+h.ids["tv"], "phone")
	h.want(t, 401, "GET", "/v1/tasks", "tv")
	h.want(t, 200, "GET", "/v1/tasks", "tablet")
	h.want(t, 204, "DELETE", "/v1/devices/"+h.ids["tablet"], "tablet") // itself: signing out
	h.want(t, 401, "GET", "/v1/tasks", "tablet")
	h.want(t, 404, "DELETE", "/v1/devices/nobody", "owner")
}

func TestTwoPeopleRemoveOnlyTheirOwn(t *testing.T) {
	h := newHome(t)
	h.pair(t, "other")
	if _, err := h.pp.Enroll("Second person", h.ids["other"]); err != nil {
		t.Fatal(err)
	}
	h.want(t, 403, "DELETE", "/v1/devices/"+h.ids["phone"], "other")
	h.want(t, 403, "DELETE", "/v1/devices/"+h.ids["tv"], "other")
	if got := h.sees(t, "other"); got != "other" {
		t.Errorf("the second person sees %q", got)
	}
	h.want(t, 204, "DELETE", "/v1/devices/"+h.ids["tv"], "owner") // the house's: the owner
}

func TestUndoForTenMinutes(t *testing.T) {
	h := newHome(t)
	tv := "/v1/devices/" + h.ids["tv"]
	h.want(t, 204, "DELETE", tv, "phone")
	h.now = h.now.Add(9*time.Minute + 59*time.Second)
	h.want(t, 401, "POST", tv+"/restore", "tv") // the removed device cannot bring itself back
	h.want(t, 403, "POST", tv+"/restore", "tablet")
	h.want(t, 204, "POST", tv+"/restore", "phone")
	h.want(t, 200, "GET", "/v1/tasks", "tv") // the same key, no new pairing
	h.want(t, 204, "POST", tv+"/restore", "phone")

	h.want(t, 204, "DELETE", tv, "phone")
	h.now = h.now.Add(5 * time.Minute)
	h.want(t, 204, "DELETE", tv, "phone") // a second tap does not start the ten minutes again
	h.now = h.now.Add(5 * time.Minute)
	h.want(t, 410, "POST", tv+"/restore", "phone")
	h.want(t, 401, "GET", "/v1/tasks", "tv")
}

func TestUndoMeetsATakenName(t *testing.T) {
	h := newHome(t)
	old := h.ids["tv"]
	h.want(t, 204, "DELETE", "/v1/devices/"+old, "phone")
	h.pair(t, "tv")
	h.want(t, 409, "POST", "/v1/devices/"+old+"/restore", "phone")
}

// A removal outlives a restart, and so does its Undo and whose device it was.
func TestRemovalAndUndoOutliveARestart(t *testing.T) {
	h := newHome(t)
	h.want(t, 200, "GET", "/v1/tasks", "phone")
	h.want(t, 204, "DELETE", "/v1/devices/"+h.ids["phone"], "owner")
	d, err := auth.Open(filepath.Join(h.dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	d.SetNow(func() time.Time { return h.now.Add(time.Minute) })
	if d.Check(h.keys["phone"]) {
		t.Fatal("the restart brought the key back")
	}
	if err := d.Restore(h.ids["phone"]); err != nil || !d.Check(h.keys["phone"]) {
		t.Fatal("no undo after a restart", err)
	}
	if p, ok := h.pp.ByDevice(h.ids["phone"]); !ok || p.Name != "Test person" {
		t.Fatal("the phone lost its person")
	}
}

func (h *home) page(t *testing.T, as string) (self string, out map[string]listed) {
	t.Helper()
	w := h.do("GET", "/v1/pair/devices", h.keys[as], "")
	var a struct {
		Self    string
		Devices []listed
	}
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatal(w.Code, w.Body, err)
	}
	out = map[string]listed{}
	for _, d := range a.Devices {
		out[d.Name] = d
	}
	return a.Self, out
}

// 025: what the Devices page lists.
func TestThePageListsEveryKey(t *testing.T) {
	h := newHome(t)
	h.now = h.now.Add(time.Hour)
	h.want(t, 200, "GET", "/v1/tasks", "tablet")
	self, ds := h.page(t, "phone")
	if self != h.ids["phone"] || len(ds) != 4 || !ds["display"].ReadOnly || ds["tv"].Person != "" || ds["phone"].Person == "" {
		t.Fatal(self, ds)
	}
	if ds["tablet"].Seen != h.now.Unix() || ds["tv"].Seen != 0 || ds["tv"].Created == 0 {
		t.Fatal("last seen", ds)
	}
	h.want(t, 204, "DELETE", "/v1/devices/"+h.ids["tv"], "phone")
	if _, ds = h.page(t, "phone"); ds["tv"].UndoUntil != h.now.Unix()+600 {
		t.Fatal(ds["tv"])
	}
	h.want(t, 404, "PUT", "/v1/pair/devices/"+h.ids["tv"], "phone") // neither removed nor another's device changes hands
	h.now = h.now.Add(10 * time.Minute)
	if _, ds = h.page(t, "phone"); len(ds) != 3 {
		t.Fatal("a removal past its undo is still listed", ds)
	}
}

func cardIDs(cs []cards.Card) string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.Title)
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

func TestCardsForNewAndRemovedDevices(t *testing.T) {
	h := newHome(t)
	if got := cardIDs(auth.Cards(h.d)(h.now)); got != "New device: display, New device: phone, New device: tablet, New device: tv" {
		t.Fatal(got)
	}
	h.now = h.now.Add(24 * time.Hour)
	if got := cardIDs(auth.Cards(h.d)(h.now)); got != "" {
		t.Fatal(got)
	}
	h.want(t, 204, "DELETE", "/v1/devices/"+h.ids["tv"], "phone")
	cs := auth.Cards(h.d)(h.now)
	if len(cs) != 1 || cs[0].Title != "tv was removed" || len(cs[0].Actions) != 1 || cs[0].Actions[0].Label != "Undo" {
		t.Fatal(cs)
	}
	if err := cs[0].Check(); err != nil {
		t.Fatal(err)
	}
	tap := `{"key":"k1","kind":"` + cs[0].Actions[0].Kind + `","args":` + string(cs[0].Actions[0].Args) + `}`
	if w := h.do("POST", "/v1/actions", h.keys["tablet"], tap); w.Code != 403 {
		t.Fatal("the wall tablet undid it", w.Code)
	}
	if w := h.do("POST", "/v1/actions", h.keys["phone"], tap); w.Code != 200 || !strings.Contains(w.Body.String(), `"done"`) {
		t.Fatal(w.Code, w.Body)
	}
	h.want(t, 200, "GET", "/v1/tasks", "tv")
	if got := cardIDs(auth.Cards(h.d)(h.now)); got != "" {
		t.Fatal(got)
	}
}
