package sync

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
)

// The cases of contract/live, part 4, against the hub's own join.
func TestJoinCases(t *testing.T) {
	b, err := os.ReadFile("../../contract/live/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		Stamp   [2]any                     `json:"stamp"`
		Data    json.RawMessage            `json:"data"`
		Deleted bool                       `json:"deleted"`
		Was     map[string]json.RawMessage `json:"was"`
	}
	var cs struct {
		Together map[string][][]string `json:"together"`
		Join     []struct {
			Name, Table string
			Now         *row
			Change      row
			Expect      struct {
				Stores  bool
				Row     row
				Clashes []map[string]any
			}
		}
	}
	if err := json.Unmarshal(b, &cs); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cs.Together, together) {
		t.Errorf("together = %v, the cases say %v", together, cs.Together)
	}
	if len(cs.Join) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cs.Join {
		change := func(r row) store.Change {
			return store.Change{Table: c.Table, ID: "x", UpdatedAt: int64(r.Stamp[0].(float64)), DeviceID: r.Stamp[1].(string), Deleted: r.Deleted, Data: r.Data}
		}
		var now *store.Change
		if c.Now != nil {
			n := change(*c.Now)
			now = &n
		}
		stored, got, clashes := join(now, sent{Change: change(c.Change), Was: c.Change.Was})
		if (stored != nil) != c.Expect.Stores {
			t.Errorf("%s: stores %v", c.Name, stored != nil)
		}
		want := change(c.Expect.Row)
		if got.UpdatedAt != want.UpdatedAt || got.DeviceID != want.DeviceID || got.Deleted != want.Deleted || !equal(got.Data, want.Data) {
			t.Errorf("%s: row %+v %s, want %+v %s", c.Name, got, got.Data, want, want.Data)
		}
		said := []map[string]any{}
		for _, x := range clashes {
			var m map[string]any
			b, _ := json.Marshal(x)
			_ = json.Unmarshal(b, &m)
			if m["table"] != c.Table || m["id"] != "x" {
				t.Errorf("%s: the clash does not name its row: %s", c.Name, b)
			}
			delete(m, "table")
			delete(m, "id")
			said = append(said, m)
		}
		if !reflect.DeepEqual(said, c.Expect.Clashes) {
			t.Errorf("%s: clashes %v, want %v", c.Name, said, c.Expect.Clashes)
		}
	}
}

type answer struct {
	Seq     int64
	Rows    []store.Change
	Clashes []clash
}

// twoDevices is a hub with a phone and a PC of one person, and sends their changes.
func twoDevices(t *testing.T) (*store.Store, func(device string, changes ...string) (int, answer)) {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	d, _ := auth.Open(filepath.Join(t.TempDir(), "d.json"))
	dir, _ := people.Open(filepath.Join(t.TempDir(), "p.json"))
	p, _ := dir.Enroll("Owner", "")
	other, _ := dir.Enroll("Ash", "")
	keys := map[string]string{}
	for name, who := range map[string]string{"phone": p.ID, "pc": p.ID, "ash": other.ID} {
		id, key, err := d.Enroll(name)
		if err != nil {
			t.Fatal(err)
		}
		keys[name] = key
		if err := dir.Link(who, id); err != nil {
			t.Fatal(err)
		}
	}
	h := Routes(http.NewServeMux(), s, "", "", d, dir)
	return s, func(device string, changes ...string) (int, answer) {
		r := httptest.NewRequest("POST", "/v1/changes", strings.NewReader(`{"changes":[`+strings.Join(changes, ",")+`]}`))
		r.Header.Set("Authorization", "Bearer "+keys[device])
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var a answer
		if w.Code == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
				t.Fatal(err)
			}
			if a.Rows == nil || a.Clashes == nil {
				t.Errorf("rows and clashes are lists, always: %s", w.Body)
			}
		}
		return w.Code, a
	}
}

func task(at int64, device, data, was string) string {
	if was != "" {
		was = `,"was":` + was
	}
	return fmt.Sprintf(`{"table":"tasks","id":"t1","updatedAt":%d,"deviceId":%q,"deleted":false,"data":%s%s}`, at, device, data, was)
}

func held(t *testing.T, s *store.Store) map[string]any {
	t.Helper()
	c, ok, err := s.Current("tasks", "t1")
	if err != nil || !ok {
		t.Fatalf("no task: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(c.Data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// hubserver-007: the PC changes the title, the phone (which has not seen that) the note. Both must stand, whoever comes first.
func TestTwoDevicesEditOneRow(t *testing.T) {
	t0 := time.Now().UnixMilli() - 60_000
	title := task(t0+2, "pc", `{"id":"t1","title":"New","notes":null}`, `{"title":"Old"}`)
	note := task(t0+1, "phone", `{"id":"t1","title":"Old","notes":"n"}`, `{"notes":null}`)
	for _, order := range [][2]string{{"pc", "phone"}, {"phone", "pc"}} {
		s, send := twoDevices(t)
		send("pc", task(t0, "pc", `{"id":"t1","title":"Old","notes":null}`, ""))
		for _, d := range order {
			c := map[string]string{"pc": title, "phone": note}[d]
			if code, a := send(d, c); code != 200 || len(a.Clashes) != 0 {
				t.Fatalf("%s: %d %v", d, code, a.Clashes)
			}
		}
		if m := held(t, s); m["title"] != "New" || m["notes"] != "n" {
			t.Errorf("%v: one edit is lost: %v", order, m)
		}
	}
}

func TestTheAnswerNamesRowsAndClashes(t *testing.T) {
	s, send := twoDevices(t)
	t0 := time.Now().UnixMilli() - 60_000
	if _, a := send("pc", task(t0, "pc", `{"id":"t1","title":"Old"}`, "")); len(a.Rows) != 0 {
		t.Errorf("a row kept as sent is not sent back: %v", a.Rows)
	}
	send("pc", task(t0+5, "pc", `{"id":"t1","title":"Bank"}`, `{"title":"Old"}`))
	late := task(t0+3, "phone", `{"id":"t1","title":"Ana","priority":2}`, `{"title":"Old","priority":null}`)
	_, a := send("phone", late)
	if len(a.Clashes) != 1 || string(a.Clashes[0].Kept["title"]) != `"Bank"` || string(a.Clashes[0].Lost["title"]) != `"Ana"` {
		t.Fatalf("clashes %+v", a.Clashes)
	}
	if len(a.Rows) != 1 || a.Rows[0].DeviceID != "hub" || a.Rows[0].UpdatedAt != t0+6 {
		t.Fatalf("rows %+v", a.Rows)
	}
	// Rule 19: the same change sent again (its answer got lost), after the PC changed the title once more.
	send("pc", task(t0+9, "pc", `{"id":"t1","title":"The bank","priority":2}`, `{"title":"Bank"}`))
	before, _ := s.Newest()
	_, a = send("phone", late)
	after, _ := s.Newest()
	if before != after || len(a.Clashes) != 0 {
		t.Errorf("sent again: %d changes and clashes %v", after-before, a.Clashes)
	}
	if len(a.Rows) != 1 || held(t, s)["title"] != "The bank" {
		t.Errorf("the phone is told how the row stands: %v", a.Rows)
	}
}

// Two edits of one row in one batch, as a phone that was away sends them.
func TestJoinInsideOneBatch(t *testing.T) {
	s, send := twoDevices(t)
	t0 := time.Now().UnixMilli() - 60_000
	send("pc", task(t0, "pc", `{"id":"t1","title":"a","notes":null}`, ""))
	send("pc", task(t0+50, "pc", `{"id":"t1","title":"pc","notes":null}`, `{"title":"a"}`))
	code, a := send("phone",
		task(t0+10, "phone", `{"id":"t1","title":"a","notes":"one"}`, `{"notes":null}`),
		task(t0+11, "phone", `{"id":"t1","title":"a","notes":"two"}`, `{"notes":"one"}`))
	if m := held(t, s); code != 200 || len(a.Clashes) != 0 || m["notes"] != "two" || m["title"] != "pc" {
		t.Errorf("%d %v %v", code, a.Clashes, m)
	}
	if len(a.Rows) != 1 {
		t.Errorf("one row, once: %v", a.Rows)
	}
}

// Joining is no way to read or change what the door keeps shut.
func TestJoinSaysNothingOfAnothersRow(t *testing.T) {
	s, send := twoDevices(t)
	t0 := time.Now().UnixMilli() - 60_000
	send("pc", task(t0, "pc", `{"id":"t1","title":"Secret"}`, ""))
	if code, _ := send("ash", task(t0+1, "ash", `{"id":"t1","title":"x"}`, `{"title":"y"}`)); code != 422 {
		t.Errorf("another person's row: %d", code)
	}
	// A row of nobody is anybody's to write, but with two people in the home nobody is told what it held.
	if _, err := s.Add([]store.Change{{Table: "tasks", ID: "t2", UpdatedAt: t0, DeviceID: "x", Data: []byte(`{"id":"t2","title":"House secret","owner":"household"}`)}}); err != nil {
		t.Fatal(err)
	}
	c := strings.Replace(task(t0-5, "ash", `{"id":"t2","title":"x"}`, `{"title":"y"}`), `"id":"t1"`, `"id":"t2"`, 1)
	if code, a := send("ash", c); code != 200 || len(a.Rows)+len(a.Clashes) != 0 {
		t.Errorf("%d %v %v", code, a.Rows, a.Clashes)
	}
}
