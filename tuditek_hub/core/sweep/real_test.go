package sweep

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/crypt"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

// VF14: the copies are real, and a night that made none says why.

// says fails unless the feed's Now lane and the card source the apps read both hold one backup card with this title.
func says(t *testing.T, f *feed.Feed, backups, title string) {
	t.Helper()
	snap, err := f.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Now) != 1 || snap.Now[0].Title != title {
		t.Errorf("feed: %+v; want %q", snap.Now, title)
	}
	got := Cards(backups)(day.Add(time.Hour))
	if len(got) != 1 || got[0].Title != title || got[0].Lane != cards.LaneNow || got[0].Check() != nil {
		t.Errorf("cards: %+v; want %q", got, title)
	}
}

func sealedIn(t *testing.T, dir string) (names []string) {
	t.Helper()
	all, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if strings.HasPrefix(e.Name(), "sync-") {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestNoKeyMeansNoCopy(t *testing.T) {
	s, path := hub(t)
	f, backups := feed.New(s, cards.NewRegistry()), t.TempDir()
	if err := Sweep(f, path, backups, nil, day); err != nil {
		t.Fatal(err)
	}
	if got := sealedIn(t, backups); len(got) != 0 {
		t.Errorf("without a key the backup folder holds %v", got)
	}
	says(t, f, backups, "Backup stopped: key missing")
	if err := Sweep(f, path, backups, key, day); err != nil {
		t.Fatal(err)
	}
	if got := Cards(backups)(day); len(got) != 0 {
		t.Errorf("a good night left the card: %+v", got)
	}
}

func TestADamagedStoreKeepsTheGoodCopies(t *testing.T) {
	s, path := hub(t)
	var many []store.Change
	for i := range 3000 {
		many = append(many, store.Change{Table: "tasks", ID: fmt.Sprint("t", i), UpdatedAt: 3, DeviceID: "d1", Data: json.RawMessage(`{"title":"a task with some words in it"}`)})
	}
	if _, err := s.Add(many); err != nil {
		t.Fatal(err)
	}
	backups := t.TempDir()
	for n := range keepBackups {
		if err := Check(path, backups, key, day.AddDate(0, 0, n-keepBackups)); err != nil {
			t.Fatal(err)
		}
	}
	good := sealedIn(t, backups)
	if err := s.Close(); err != nil { // everything is in the one file now
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	for i := 40 * 4096; i < 44*4096; i++ { // four pages in the middle of the rows
		b[i] ^= 0x5a
	}
	os.WriteFile(path, b, 0o600)

	other, _ := hub(t) // the feed of this test must not stand in the damaged file
	f := feed.New(other, cards.NewRegistry())
	if err := Sweep(f, path, backups, key, day); err != nil {
		t.Fatal(err)
	}
	if got := sealedIn(t, backups); fmt.Sprint(got) != fmt.Sprint(good) {
		t.Errorf("after a damaged night the copies are %v, were %v", got, good)
	}
	says(t, f, backups, "Backup stopped: the Hub's data is damaged")
	if l := ReadLast(backups, day); l.Copy || l.OK {
		t.Errorf("health: %+v", l)
	}
}

func TestAMissedNightIsMadeUp(t *testing.T) {
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.UTC) }
	for _, c := range []struct {
		why             string
		now, last, want time.Time
	}{
		{"ran this morning", at(15, 9, 0), at(15, 5, 0), at(16, 5, 0)},
		{"off at five", at(15, 9, 0), at(14, 5, 0), at(15, 9, 10)},
		{"never ran", at(15, 9, 0), time.Time{}, at(15, 9, 10)},
		{"started before five, last night was made", at(15, 4, 0), at(14, 5, 0), at(15, 5, 0)},
		{"missed, but five is nearer", at(15, 4, 55), at(13, 5, 0), at(15, 5, 0)},
	} {
		if got := firstRun(c.now, c.last, 5); !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", c.why, got, c.want)
		}
	}
}

func TestAVanishedPhotoComesBack(t *testing.T) {
	s, path := hub(t)
	f, backups := feed.New(s, cards.NewRegistry()), t.TempDir()
	photo, receipt, lost := keep(t, path, []byte("a photo")), keep(t, path, []byte("a receipt")), strings.Repeat("ab", 32)
	row := func(table, id, data string) store.Change {
		return store.Change{Table: table, ID: id, UpdatedAt: 5, DeviceID: "hub", Data: json.RawMessage(data)}
	}
	if _, err := s.Add([]store.Change{
		row("shares", "s", `{"fileRef":"sha256:`+photo+`"}`), row("notes", "n", `{"fileRef":null}`), row("shares", "bad", `[1]`),
		row("things", "t", `{"files":[{"sha256":"`+receipt+`"}]}`)}); err != nil {
		t.Fatal(err)
	}
	night := func(n int) Last {
		t.Helper()
		if err := Sweep(f, path, backups, key, day.AddDate(0, 0, n)); err != nil {
			t.Fatal(err)
		}
		return ReadLast(backups, day.AddDate(0, 0, n))
	}
	if l := night(0); !l.OK || l.Files != 2 {
		t.Fatalf("first night: %+v", l)
	}
	files := filepath.Join(filepath.Dir(path), "files")
	os.Remove(filepath.Join(files, photo))
	os.Remove(filepath.Join(files, receipt))
	l := night(0)
	if l.OK || !l.Copy || !strings.Contains(l.Restore, "2 photos or papers were missing on the hub and are put back") {
		t.Errorf("%+v", l)
	}
	says(t, f, backups, "A photo or paper needs a look")
	for name, want := range map[string]string{photo: "a photo", receipt: "a receipt"} {
		if b, _ := os.ReadFile(filepath.Join(files, name)); string(b) != want {
			t.Errorf("%q did not come back: %q", want, b)
		}
	}
	if l := night(1); !l.OK || l.Files != 2 {
		t.Errorf("the night after: %+v", l)
	}

	s.Add([]store.Change{row("shares", "gone", `{"fileRef":"sha256:`+lost+`"}`)})
	if l := night(2); l.OK || !l.Copy || l.Files != 2 || !strings.Contains(l.Restore, "1 photos or papers are missing on the hub and not in the backup") {
		t.Errorf("%+v", l)
	}
}

// A photo that rots without changing its size is found in its turn, and its good copy takes its place.
func TestADamagedPhotoIsPutBack(t *testing.T) {
	_, path := hub(t)
	backups := t.TempDir()
	name := keep(t, path, []byte("a photo"))
	if _, err := keepFiles(path, backups, key, day); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(path), "files", name)
	os.WriteFile(file, []byte("a phot0"), 0o600)
	if _, err := keepFiles(path, backups, key, day); err == nil || !strings.Contains(err.Error(), "put back") {
		t.Errorf("err = %v", err)
	}
	if b, _ := os.ReadFile(file); string(b) != "a photo" {
		t.Errorf("the file is %q", b)
	}
}

// A backup from before VF14 was sealed in one piece; it still restores.
func TestAnOldBackupStillRestores(t *testing.T) {
	s, path := hub(t)
	s.Close()
	plain, _ := os.ReadFile(path)
	backups := t.TempDir()
	if err := crypt.WriteFile(filepath.Join(backups, "sync-2026-12-01.sealed"), plain, key); err != nil {
		t.Fatal(err)
	}
	// A newer one that does not open is passed over.
	os.WriteFile(filepath.Join(backups, "sync-2026-12-02.sealed"), []byte(fileMagic+"cut off"), 0o600)
	to := filepath.Join(t.TempDir(), "new")
	used, _, err := Restore(backups, to, key)
	if err != nil || used != "sync-2026-12-01.sealed" {
		t.Fatalf("used %q, %v", used, err)
	}
	back, err := store.OpenStore(filepath.Join(to, "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer back.Close()
	if rows, err := back.Latest("tasks"); err != nil || len(rows) != 2 {
		t.Errorf("%d rows, %v", len(rows), err)
	}
}
