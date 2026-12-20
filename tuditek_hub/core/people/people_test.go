package people

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVisibleSharedForEveryone(t *testing.T) {
	shared := Item{Owner: "ana", Shared: true}
	if !Visible("ben", false, false, shared) || !Visible("ben", true, false, shared) {
		t.Fatal("a shared item must show to a second person, also in House mode")
	}
}

func TestVisiblePrivateOnlyForOwner(t *testing.T) {
	private := Item{Owner: "ana", Shared: false}
	if !Visible("ana", false, false, private) {
		t.Fatal("owner must see own private item")
	}
	if Visible("ben", false, false, private) {
		t.Fatal("second person must not see Ana's private item")
	}
}

func TestHouseModeHidesPrivateUntilUnlocked(t *testing.T) {
	private := Item{Owner: "ana", Shared: false}
	if Visible("ana", true, false, private) {
		t.Fatal("House mode must hide private items before the PIN unlocks")
	}
	if !Visible("ana", true, true, private) {
		t.Fatal("after unlock the owner sees own private item")
	}
}

func TestValidItemNeedsOwner(t *testing.T) {
	if ValidItem(Item{Owner: "  "}) == nil {
		t.Fatal("blank owner must be refused")
	}
	if ValidItem(Item{Owner: "ana"}) != nil {
		t.Fatal("owner set must pass")
	}
}

func TestEnrollOnePersonPerDevice(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "people.json"))
	if err != nil {
		t.Fatal(err)
	}
	ana, err := d.Enroll("Ana", "dev-ana")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Enroll("Ben", "dev-ana"); err != ErrDevice {
		t.Fatalf("second person on the same device: got %v, want ErrDevice", err)
	}
	if _, err := d.Enroll("   ", "dev-x"); err != ErrBadName {
		t.Fatalf("blank name: got %v", err)
	}
	got, ok := d.ByDevice("dev-ana")
	if !ok || got.ID != ana.ID {
		t.Fatal("device must resolve to its person")
	}
	if _, ok := d.ByDevice(""); ok {
		t.Fatal("empty device key must match nobody")
	}
}

func TestHousePINAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "people.json")
	d, _ := Open(path)
	if d.UnlockHouse("1234") {
		t.Fatal("no PIN set: nothing unlocks")
	}
	if err := d.SetHousePIN("12a4"); err != ErrBadPIN {
		t.Fatalf("non-digit PIN: got %v", err)
	}
	if err := d.SetHousePIN("1234"); err != nil {
		t.Fatal(err)
	}
	if d.UnlockHouse("4321") || !d.UnlockHouse("1234") {
		t.Fatal("only the right PIN unlocks")
	}
	d.Enroll("Ana", "dev-ana")
	again, _ := Open(path)
	if !again.UnlockHouse("1234") {
		t.Fatal("PIN must survive a restart")
	}
	if p, ok := again.ByDevice("dev-ana"); !ok || p.Name != "Ana" {
		t.Fatal("people must survive a restart")
	}
}

// BCX6h: a person keeps several devices, a device moves between people but never belongs to two, and "" is the house.
func TestLinkSeveralDevicesOnePersonEach(t *testing.T) {
	path := filepath.Join(t.TempDir(), "people.json")
	d, _ := Open(path)
	ana, _ := d.Enroll("Ana", "")
	ben, _ := d.Enroll("Ben", "dev-ben")
	if len(ana.DeviceIDs) != 0 {
		t.Fatalf("a person added with no device has %v", ana.DeviceIDs)
	}
	if err := d.Link(ana.ID, "dev-phone"); err != nil {
		t.Fatal(err)
	}
	if err := d.Link(ana.ID, "dev-watch"); err != nil {
		t.Fatal(err)
	}
	for _, dev := range []string{"dev-phone", "dev-watch"} {
		if p, ok := d.ByDevice(dev); !ok || p.ID != ana.ID {
			t.Fatalf("%s must be Ana's", dev)
		}
	}
	if err := d.Link(ben.ID, "dev-watch"); err != nil {
		t.Fatal(err)
	}
	if p, _ := d.ByDevice("dev-watch"); p.ID != ben.ID {
		t.Fatal("the watch must move to Ben")
	}
	if p, _ := d.ByID(ana.ID); len(p.DeviceIDs) != 1 || p.DeviceIDs[0] != "dev-phone" {
		t.Fatalf("one device belongs to two people: Ana still has %v", p.DeviceIDs)
	}
	if _, err := d.Enroll("Cleo", "dev-phone"); err != ErrDevice {
		t.Fatalf("enrolling a taken device: %v", err)
	}
	if err := d.Link(ana.ID, "dev-phone"); err != nil { // linking twice keeps one entry
		t.Fatal(err)
	}
	if p, _ := d.ByID(ana.ID); len(p.DeviceIDs) != 1 {
		t.Fatalf("linked twice: %v", p.DeviceIDs)
	}
	if err := d.Link("", "dev-phone"); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.ByDevice("dev-phone"); ok {
		t.Fatal("a House device must have no person")
	}
	if d.Link("nobody", "dev-x") != ErrNotFound || d.Link(ana.ID, "") != ErrNotFound {
		t.Fatal("an unknown person or an empty device must be refused")
	}
	again, _ := Open(path)
	if p, ok := again.ByDevice("dev-watch"); !ok || p.ID != ben.ID {
		t.Fatal("links must survive a restart")
	}
}

// A people file written before BCX6h (one "deviceId" per person) still loads, and saves in the new shape.
func TestOldPeopleFileLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "people.json")
	old := `{"people":[{"id":"p1","name":"Ana","deviceId":"dev-ana","created":1},{"id":"p2","name":"Ben","deviceId":"","created":2}],"house":{}}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := d.ByDevice("dev-ana"); !ok || p.ID != "p1" {
		t.Fatal("the old single device must still resolve")
	}
	if p, _ := d.ByID("p2"); len(p.DeviceIDs) != 0 {
		t.Fatalf("an empty old deviceId became %v", p.DeviceIDs)
	}
	if err := d.Link("p1", "dev-watch"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), `"deviceId"`) || !strings.Contains(string(raw), `"deviceIds"`) {
		t.Fatalf("saved file keeps the old shape: %s", raw)
	}
	again, _ := Open(path)
	if p, _ := again.ByID("p1"); len(p.DeviceIDs) != 2 {
		t.Fatalf("after save Ana has %v", p.DeviceIDs)
	}
}
