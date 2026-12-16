package sweep

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/crypt"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

var day = time.Date(2026, 12, 15, 5, 0, 0, 0, time.UTC)

// key is the test hub key; the backups are sealed with it.
var key, _ = crypt.NewKey()

// hub returns a store with two changes in it, and the store file path.
func hub(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sync.db")
	s, err := store.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.Add([]store.Change{
		{Table: "tasks", ID: "a", UpdatedAt: 1, DeviceID: "d1"},
		{Table: "tasks", ID: "b", UpdatedAt: 2, DeviceID: "d1"},
	}); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func TestCheckPassesOnAGoodStore(t *testing.T) {
	_, path := hub(t)
	if err := Check(path, t.TempDir(), key, day); err != nil {
		t.Fatalf("Check on a good store: %v", err)
	}
}

func TestCheckFailsWhenTheStoreIsMissing(t *testing.T) {
	if err := Check(filepath.Join(t.TempDir(), "gone.db"), t.TempDir(), key, day); err == nil {
		t.Fatal("Check on a missing store passed; want an error")
	}
}

func TestSweepPostsANowItemOnFailureAndClearsItAfterAPass(t *testing.T) {
	s, path := hub(t)
	f := feed.New(s, cards.NewRegistry())
	backups := t.TempDir()

	if err := Sweep(f, filepath.Join(t.TempDir(), "gone.db"), backups, key, day); err != nil {
		t.Fatalf("Sweep failure path: %v", err)
	}
	snap, _ := f.Snapshot()
	if len(snap.Now) != 1 || snap.Now[0].ID != itemID || snap.Now[0].Lane != cards.LaneNow {
		t.Fatalf("after a failure, Now = %+v; want one %q item", snap.Now, itemID)
	}

	if err := Sweep(f, path, backups, key, day); err != nil {
		t.Fatalf("Sweep pass path: %v", err)
	}
	snap, _ = f.Snapshot()
	if len(snap.Now) != 0 {
		t.Fatalf("after a pass, Now still has %d items; want 0", len(snap.Now))
	}
}

func TestNextRunIsTheNextHour(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 15, h, m, 0, 0, time.UTC) }
	cases := []struct {
		now  time.Time
		want time.Time
	}{
		{at(4, 30), at(5, 0)},
		{at(5, 0), at(5, 0).AddDate(0, 0, 1)}, // exactly on the hour waits a day
		{at(6, 0), at(5, 0).AddDate(0, 0, 1)},
	}
	for _, c := range cases {
		if got := nextRun(c.now, 5); !got.Equal(c.want) {
			t.Errorf("nextRun(%v) = %v; want %v", c.now, got, c.want)
		}
	}
}
