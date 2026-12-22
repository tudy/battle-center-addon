package sync

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
)

// The rows of contract/tasks/README.md with every new field set.
var contractRows = []struct{ table, id, data string }{
	{"tasks", "t1", `{"id":"t1","title":"Gym & swim","date":"2026-12-22","time":"18:00","recurrence":"times:3","createdOn":"2026-12-01","done":false,"deleted":false,"updatedAt":1766361600000,"deviceId":"phone","notes":null,"remindBefore":15,"priority":1,"listId":"l1","parentId":null,"order":2}`},
	{"tasks", "t2", `{"id":"t2","title":"Pack bag","date":null,"time":null,"recurrence":null,"createdOn":"2026-12-01","priority":0,"listId":"l1","parentId":"t1","order":0}`},
	{"lists", "l1", `{"id":"l1","name":"Health","color":"accent","order":1}`},
	{"prefs", "snoozeChoices", `{"id":"snoozeChoices","value":[10,60,{"at":"18:00"}],"shared":true}`},
}

// fields reads a row's data; numbers keep their exact text, so 1766361600000 turning into 1.7663616e+12 is a change.
func fields(t *testing.T, data string) map[string]any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(data))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestContractRowsComeBackUnchanged(t *testing.T) {
	dir := t.TempDir()
	devices, err := auth.Open(filepath.Join(dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	dirp, err := people.Open(filepath.Join(dir, "people.json"))
	if err != nil {
		t.Fatal(err)
	}
	devID, key, err := devices.Enroll("phone")
	if err != nil {
		t.Fatal(err)
	}
	p, err := dirp.Enroll("A", devID)
	if err != nil {
		t.Fatal(err)
	}
	h := httptest.NewServer(Routes(http.NewServeMux(), newStore(t), "secret", "", devices, dirp))
	defer h.Close()

	var sent []store.Change
	for _, r := range contractRows {
		sent = append(sent, store.Change{Table: r.table, ID: r.id, UpdatedAt: 1766361600000, DeviceID: "phone", Data: json.RawMessage(r.data)})
	}
	body, _ := json.Marshal(map[string]any{"deviceId": "phone", "changes": sent})
	if r := do(t, "POST", h.URL+"/v1/changes", "Bearer "+key, string(body)); r.StatusCode != 200 {
		t.Fatal(r.StatusCode)
	}

	for who, bearer := range map[string]string{"the phone": key, "the household": "secret"} {
		var g struct{ Changes []store.Change }
		if err := json.NewDecoder(do(t, "GET", h.URL+"/v1/changes?since=0", "Bearer "+bearer, "").Body).Decode(&g); err != nil {
			t.Fatal(err)
		}
		if len(g.Changes) != len(contractRows) {
			t.Fatalf("%s got %d rows, want %d", who, len(g.Changes), len(contractRows))
		}
		for i, r := range contractRows {
			c := g.Changes[i]
			want := fields(t, r.data)
			want["owner"] = p.ID // the one field the hub adds
			if got := fields(t, string(c.Data)); c.Table != r.table || c.ID != r.id || !reflect.DeepEqual(got, want) {
				t.Errorf("%s got %s/%s\n%v\nwant %s/%s\n%v", who, c.Table, c.ID, got, r.table, r.id, want)
			}
		}
	}
}

func TestHouseDeviceGetsPrefsButNotAPrivateList(t *testing.T) {
	var cs []store.Change
	for _, r := range contractRows {
		if r.table == "tasks" {
			continue
		}
		c, err := stampOwner(store.Change{Table: r.table, ID: r.id, Data: json.RawMessage(r.data)}, "A")
		if err != nil {
			t.Fatal(err)
		}
		cs = append(cs, c)
	}
	if got := ids(VisibleChanges(Viewer{Person: "A", House: true}, cs)); got != "snoozeChoices" {
		t.Fatalf("a locked House device gets %q, want only the prefs row", got)
	}
	if got := ids(VisibleChanges(Viewer{Person: "A"}, cs)); got != "l1,snoozeChoices" {
		t.Fatalf("the owner's phone gets %q, want both", got)
	}
}
