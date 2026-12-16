package people

import (
	"path/filepath"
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
