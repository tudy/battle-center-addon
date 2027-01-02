package sync

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
)

// VF14: knowing a row's id is not enough to write over it.
func TestAnotherPersonsRowIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	devices, _ := auth.Open(filepath.Join(dir, "devices.json"))
	dirp, _ := people.Open(filepath.Join(dir, "people.json"))
	person := func(name string) (id, key string) {
		dev, key, _ := devices.Enroll(name + "'s phone")
		p, err := dirp.Enroll(name, dev)
		if err != nil {
			t.Fatal(err)
		}
		return p.ID, key
	}
	a, aKey := person("A")
	s := newStore(t)
	h := httptest.NewServer(Routes(http.NewServeMux(), s, "secret", "", devices, dirp))
	defer h.Close()
	at := 0
	send := func(key, id, data string, deleted bool) int {
		t.Helper()
		at++
		return do(t, "POST", h.URL+"/v1/changes", "Bearer "+key,
			fmt.Sprintf(`{"changes":[{"table":"tasks","id":%q,"updatedAt":%d,"deviceId":"p","deleted":%v,"data":%s}]}`, id, at, deleted, data)).StatusCode
	}
	held := func(id string) string {
		c, _, err := s.Current("tasks", id)
		if err != nil {
			t.Fatal(err)
		}
		var d struct{ Title, Owner string }
		json.Unmarshal(c.Data, &d)
		return d.Title + " of " + d.Owner
	}

	// The home's only person may write everything, also a row left by someone who is gone.
	if got := send("secret", "gone", `{"title":"old","owner":"somebody-gone"}`, false); got != 200 {
		t.Fatal(got)
	}
	if got := send(aKey, "gone", `{"title":"mine now"}`, false); got != 200 || held("gone") != "mine now of "+a {
		t.Errorf("one person: %d, %s", got, held("gone"))
	}

	b, bKey := person("B")
	send(aKey, "private", `{"title":"A's"}`, false)
	send(aKey, "shared", `{"title":"A's","shared":true}`, false)
	send("secret", "nobody's", `{"title":"the home's"}`, false)
	for name, c := range map[string]struct {
		key, id, data string
		deleted       bool
		want          int
		holds         string
	}{
		"B writes over it":           {bKey, "private", `{"title":"B's"}`, false, 422, "A's of " + a},
		"B says it is B's":           {bKey, "private", `{"title":"B's","owner":"` + b + `"}`, false, 422, "A's of " + a},
		"B says it is A's":           {bKey, "private", `{"title":"B's","owner":"` + a + `"}`, false, 422, "A's of " + a},
		"B deletes it":               {bKey, "private", `null`, true, 422, "A's of " + a},
		"B ticks a shared one":       {bKey, "shared", `{"title":"by B","shared":true}`, false, 200, "by B of " + a},
		"B takes a shared one":       {bKey, "shared", `{"title":"by B","shared":true,"owner":"` + b + `"}`, false, 200, "by B of " + a},
		"the home's own is for both": {bKey, "nobody's", `{"title":"by B"}`, false, 200, "by B of " + b},
	} {
		if got := send(c.key, c.id, c.data, c.deleted); got != c.want || held(c.id) != c.holds {
			t.Errorf("%s: %d, the store holds %q; want %d and %q", name, got, held(c.id), c.want, c.holds)
		}
	}
	if got := send(aKey, "private", `{"title":"A's again"}`, false); got != 200 || held("private") != "A's again of "+a {
		t.Errorf("A's own: %d, %s", got, held("private"))
	}
	if got := send("secret", "private", `{"title":"by the wall tablet"}`, false); got != 200 || held("private") != "by the wall tablet of "+a {
		t.Errorf("the household: %d, %s", got, held("private"))
	}
}

// The answer is sent in pages of 1,000, and a device cannot tell.
func TestManyChangesComeWhole(t *testing.T) {
	s := newStore(t)
	var cs []store.Change
	const n = 2*store.PageSize + 7
	for i := range n {
		cs = append(cs, store.Change{Table: "tasks", ID: fmt.Sprint(i), UpdatedAt: 1, DeviceID: "d", Data: json.RawMessage(`{"title":"<b>&é"}`)})
	}
	cs[5].Data = json.RawMessage(`{"cut off`) // from a damaged file: left out, not the end of every sync
	top, err := s.Add(cs)
	if err != nil {
		t.Fatal(err)
	}
	h := httptest.NewServer(Routes(http.NewServeMux(), s, "secret", "", nil, nil))
	defer h.Close()
	for since, want := range map[int64]int{0: n - 1, top - 1: 1, top: 0, top + 50: 0} {
		var g struct {
			Seq     int64
			Hub     string
			Now     int64
			Changes []store.Change
		}
		r := do(t, "GET", h.URL+fmt.Sprintf("/v1/changes?since=%d", since), "Bearer secret", "")
		if err := json.NewDecoder(r.Body).Decode(&g); err != nil {
			t.Fatal(err)
		}
		if len(g.Changes) != want || g.Changes == nil || g.Seq != top || g.Hub != s.ID() || g.Now == 0 {
			t.Errorf("since %d: %d changes, seq %d, hub %q; want %d and %d", since, len(g.Changes), g.Seq, g.Hub, want, top)
		}
		if want > 0 {
			var d struct{ Title string }
			if json.Unmarshal(g.Changes[0].Data, &d); d.Title != "<b>&é" {
				t.Errorf("a row changed on the way: %s", g.Changes[0].Data)
			}
		}
	}
}
