package sync

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
)

func row(id, owner string, shared bool) store.Change {
	d, _ := json.Marshal(map[string]any{"title": id, "owner": owner, "shared": shared})
	return store.Change{Table: "tasks", ID: id, UpdatedAt: 1, DeviceID: "d", Data: d}
}

func ids(cs []store.Change) string {
	var s []string
	for _, c := range cs {
		s = append(s, c.ID)
	}
	return strings.Join(s, ",")
}

func TestPersonBNeverGetsAPrivateTask(t *testing.T) {
	cs := []store.Change{row("a-private", "A", false), row("a-shared", "A", true)}
	if got := ids(VisibleChanges(Viewer{Person: "B"}, cs)); got != "a-shared" {
		t.Fatalf("B sees %q, want only a-shared", got)
	}
	if got := ids(VisibleChanges(Viewer{Person: "A"}, cs)); got != "a-private,a-shared" {
		t.Fatalf("A sees %q, want both", got)
	}
}

func TestHouseholdOwnerSeesEverything(t *testing.T) {
	cs := []store.Change{row("a-private", "A", false), row("b-private", "B", false)}
	if got := ids(VisibleChanges(Viewer{Household: true}, cs)); got != "a-private,b-private" {
		t.Fatalf("household sees %q", got)
	}
}

func TestHouseModeHidesPrivateUntilUnlocked(t *testing.T) {
	cs := []store.Change{row("a-private", "A", false), row("a-shared", "A", true)}
	if got := ids(VisibleChanges(Viewer{Person: "A", House: true}, cs)); got != "a-shared" {
		t.Fatalf("locked House screen shows %q, want only a-shared", got)
	}
	if got := ids(VisibleChanges(Viewer{Person: "A", House: true, Unlocked: true}, cs)); got != "a-private,a-shared" {
		t.Fatalf("unlocked House screen shows %q", got)
	}
}

func TestVisibleTasksFiltersTheSameWay(t *testing.T) {
	a, _ := json.Marshal(map[string]any{"id": "a-private", "owner": "A"})
	b, _ := json.Marshal(map[string]any{"id": "b-shared", "owner": "B", "shared": true})
	got := VisibleTasks(Viewer{Person: "C"}, []json.RawMessage{a, b})
	if len(got) != 1 || string(got[0]) != string(b) {
		t.Fatalf("C sees %s", got)
	}
}

func TestStampOwnerGivesAnOwnerlessRowTheSignersOwner(t *testing.T) {
	bare := store.Change{Table: "tasks", ID: "x", Data: json.RawMessage(`{"title":"x"}`)}
	got, err := stampOwner(bare, "B-id")
	if err != nil || itemOf(got.Data).Owner != "B-id" {
		t.Fatalf("stamped owner = %q, err %v; want B-id", itemOf(got.Data).Owner, err)
	}
	owned := row("y", "A", false)
	if got, _ := stampOwner(owned, "B-id"); itemOf(got.Data).Owner != "A" {
		t.Fatalf("an existing owner was overwritten: %q", itemOf(got.Data).Owner)
	}
	meta := store.Change{Table: "meta", ID: "imported", Data: json.RawMessage(`{}`)}
	if got, _ := stampOwner(meta, "B-id"); itemOf(got.Data).Owner != "" {
		t.Fatalf("meta row was stamped: %s", got.Data)
	}
}

func TestOwnerNotAPersonCountsAsHousehold(t *testing.T) {
	cs := []store.Change{row("legacy-private", "tudy", false), row("legacy-shared", "tudy", true)}
	if got := ids(VisibleChanges(Viewer{Household: true}, cs)); got != "legacy-private,legacy-shared" {
		t.Fatalf("household sees %q", got)
	}
	if got := ids(VisibleChanges(Viewer{Person: "B"}, cs)); got != "legacy-shared" {
		t.Fatalf("person B sees %q, want only the shared row", got)
	}
}

func TestPostWithNoOwnerIsOwnedByTheSigner(t *testing.T) {
	dir := t.TempDir()
	devices, _ := auth.Open(filepath.Join(dir, "devices.json"))
	dirp, _ := people.Open(filepath.Join(dir, "people.json"))
	devID, bKey, _ := devices.Enroll("B's phone")
	bp, _ := dirp.Enroll("B", devID)
	h := httptest.NewServer(Routes(http.NewServeMux(), newStore(t), "secret", "", devices, dirp))
	defer h.Close()
	body := `{"changes":[{"table":"tasks","id":"b-new","updatedAt":1,"deviceId":"p","data":{"title":"B"}}]}`
	if r := do(t, "POST", h.URL+"/v1/changes", "Bearer "+bKey, body); r.StatusCode != 200 {
		t.Fatal(r.StatusCode)
	}
	var g struct{ Changes []store.Change }
	json.NewDecoder(do(t, "GET", h.URL+"/v1/changes?since=0", "Bearer secret", "").Body).Decode(&g)
	if len(g.Changes) != 1 || itemOf(g.Changes[0].Data).Owner != bp.ID {
		t.Fatalf("household sees %+v; want the row owned by B (%s)", g.Changes, bp.ID)
	}
}

func TestGetFiltersByDeviceKeyPerson(t *testing.T) {
	dir := t.TempDir()
	devices, err := auth.Open(filepath.Join(dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	people, err := people.Open(filepath.Join(dir, "people.json"))
	if err != nil {
		t.Fatal(err)
	}
	devID, bKey, _ := devices.Enroll("B's phone")
	if _, err := people.Enroll("B", devID); err != nil {
		t.Fatal(err)
	}
	h := httptest.NewServer(Routes(http.NewServeMux(), newStore(t), "secret", "", devices, people))
	defer h.Close()
	body := `{"changes":[` +
		`{"table":"tasks","id":"a-private","updatedAt":1,"deviceId":"p","data":{"owner":"A"}},` +
		`{"table":"tasks","id":"a-shared","updatedAt":1,"deviceId":"p","data":{"owner":"A","shared":true}}]}`
	if r := do(t, "POST", h.URL+"/v1/changes", "Bearer secret", body); r.StatusCode != 200 {
		t.Fatal(r.StatusCode)
	}
	var b struct{ Changes []store.Change }
	json.NewDecoder(do(t, "GET", h.URL+"/v1/changes?since=0", "Bearer "+bKey, "").Body).Decode(&b)
	if got := ids(b.Changes); got != "a-shared" {
		t.Fatalf("B sees %q, want only a-shared", got)
	}
	var all struct{ Changes []store.Change }
	json.NewDecoder(do(t, "GET", h.URL+"/v1/changes?since=0", "Bearer secret", "").Body).Decode(&all)
	if got := ids(all.Changes); got != "a-private,a-shared" {
		t.Fatalf("household sees %q, want both", got)
	}
}

// SC1: a device key enrolled for no person is the owner's own phone; it sees every row, as the shared token does.
func TestDeviceKeyWithNoPersonIsHousehold(t *testing.T) {
	dir := t.TempDir()
	devices, _ := auth.Open(filepath.Join(dir, "devices.json"))
	dirp, _ := people.Open(filepath.Join(dir, "people.json"))
	_, key, _ := devices.Enroll("phone")
	h := httptest.NewServer(Routes(http.NewServeMux(), newStore(t), "secret", "", devices, dirp))
	defer h.Close()
	body := `{"changes":[{"table":"tasks","id":"old","updatedAt":1,"deviceId":"p","data":{"title":"t"}}]}`
	if r := do(t, "POST", h.URL+"/v1/changes", "Bearer secret", body); r.StatusCode != 200 {
		t.Fatal(r.StatusCode)
	}
	var g struct{ Changes []store.Change }
	json.NewDecoder(do(t, "GET", h.URL+"/v1/changes?since=0", "Bearer "+key, "").Body).Decode(&g)
	if got := ids(g.Changes); got != "old" {
		t.Fatalf("the owner's phone sees %q, want the household row", got)
	}
}
