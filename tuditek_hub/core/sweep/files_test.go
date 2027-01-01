package sweep

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/crypt"
	"github.com/tudy/tuditek-hub/core/feed"
)

// keep puts a file where the hub keeps uploads and returns its name.
func keep(t *testing.T, store string, b []byte) string {
	t.Helper()
	sum := sha256.Sum256(b)
	name := hex.EncodeToString(sum[:])
	dir := filepath.Join(filepath.Dir(store), "files")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestPiecesSealAndOpen(t *testing.T) {
	for _, n := range []int{0, 1, piece - 1, piece, piece + 1, 3 * piece} {
		plain := bytes.Repeat([]byte("x"), n)
		var sealed, back bytes.Buffer
		if err := seal(&sealed, bytes.NewReader(plain), key); err != nil {
			t.Fatal(err)
		}
		if int64(sealed.Len()) != sealedSize(int64(n)) {
			t.Errorf("%d bytes: sealed is %d, sealedSize says %d", n, sealed.Len(), sealedSize(int64(n)))
		}
		if err := unseal(&back, bytes.NewReader(sealed.Bytes()), key); err != nil || !bytes.Equal(back.Bytes(), plain) {
			t.Errorf("%d bytes: did not come back: %v", n, err)
		}
	}
	var sealed bytes.Buffer
	seal(&sealed, bytes.NewReader(make([]byte, 3*piece)), key)
	b, head, one := sealed.Bytes(), len(fileMagic)+saltSize, piece+tagSize
	swapped := bytes.Clone(b)
	copy(swapped[head:], b[head+one:head+2*one])
	copy(swapped[head+one:], b[head:head+one])
	flipped := bytes.Clone(b)
	flipped[len(b)/2] ^= 1
	other, _ := crypt.NewKey()
	for name, c := range map[string]struct{ blob, key []byte }{
		"the last piece cut off": {b[:head+2*one], key}, "only the head": {b[:head], key}, "two pieces swapped": {swapped, key},
		"one bit changed": {flipped, key}, "another key": {b, other}, "not sealed": {make([]byte, 100), key},
	} {
		if unseal(io.Discard, bytes.NewReader(c.blob), c.key) == nil {
			t.Errorf("%s: opened", name)
		}
	}
}

func TestFilesAreSealedOnceAndMadeAgainWhenBroken(t *testing.T) {
	s, path := hub(t)
	f, backups := feed.New(s, cards.NewRegistry()), t.TempDir()
	var names []string
	for _, text := range []string{"receipt-marker one", "receipt-marker two", "receipt-marker three"} {
		names = append(names, keep(t, path, []byte(text)))
	}
	os.WriteFile(filepath.Join(filepath.Dir(path), "files", "up-123"), []byte("receipt-marker on its way"), 0o600)
	os.WriteFile(filepath.Join(filepath.Dir(path), "people.json"), []byte(`{"people":["receipt-marker"]}`), 0o600)
	at := func(name string) string { return filepath.Join(backups, "files", name+".sealed") }
	night := func(n int) {
		t.Helper()
		now := day.AddDate(0, 0, n)
		if err := Sweep(f, path, backups, key, now); err != nil {
			t.Fatal(err)
		}
		if l := ReadLast(backups, now); !l.OK || l.Files != 3 {
			t.Fatalf("night %d: %+v; want ok with 3 files", n, l)
		}
		for _, name := range names {
			if err := openCopy(filepath.Dir(at(name)), name, key, io.Discard); err != nil {
				t.Errorf("night %d: %v", n, err)
			}
		}
	}
	night(0)
	all, _ := os.ReadDir(filepath.Join(backups, "files"))
	if len(all) != 3 {
		t.Errorf("the backup holds %d files, want 3", len(all))
	}
	filepath.Walk(backups, func(p string, fi os.FileInfo, _ error) error {
		if b, _ := os.ReadFile(p); !fi.IsDir() && bytes.Contains(b, []byte("receipt-marker")) {
			t.Errorf("%s is a plain copy", p)
		}
		return nil
	})

	// Nothing new: nothing written.
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	same := []string{at(names[0]), at(names[1]), at(names[2]), filepath.Join(backups, "people.json.sealed")}
	for _, p := range same {
		os.Chtimes(p, old, old)
	}
	night(1)
	for _, p := range same {
		if fi, err := os.Stat(p); err != nil || !fi.ModTime().Equal(old) {
			t.Errorf("%s was written again", p)
		}
	}

	// One gone, one cut short, one with a changed byte: all made again.
	os.Remove(at(names[0]))
	os.Truncate(at(names[1]), 20)
	b, _ := os.ReadFile(at(names[2]))
	b[len(b)-1] ^= 1
	os.WriteFile(at(names[2]), b, 0o600)
	night(2)
}

// Every copy gets its turn to be opened, not only the newest.
func TestEveryCopyIsOpenedInTurn(t *testing.T) {
	_, path := hub(t)
	backups := t.TempDir()
	var names []string
	for i := range 20 {
		names = append(names, keep(t, path, []byte{byte(i)}))
	}
	if _, err := keepFiles(path, backups, key, day); err != nil {
		t.Fatal(err)
	}
	for _, name := range names { // broken, but as long as before
		p := filepath.Join(backups, "files", name+".sealed")
		b, _ := os.ReadFile(p)
		b[len(b)-1] ^= 1
		os.WriteFile(p, b, 0o600)
	}
	for n := range 8 {
		if _, err := keepFiles(path, backups, key, day.AddDate(0, 0, n)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range names {
		if err := openCopy(filepath.Join(backups, "files"), name, key, io.Discard); err != nil {
			t.Errorf("not looked at in 8 nights: %v", err)
		}
	}
}

func TestFilesThatCannotBeKeptPostTheCard(t *testing.T) {
	s, path := hub(t)
	f := feed.New(s, cards.NewRegistry())
	name := keep(t, path, []byte("a photo"))
	failed := func(why, backups string, key []byte) {
		t.Helper()
		if err := Sweep(f, path, backups, key, day); err != nil {
			t.Fatal(err)
		}
		snap, _ := f.Snapshot()
		if len(snap.Now) != 1 || snap.Now[0].ID != itemID || !strings.Contains(snap.Now[0].Body, why) {
			t.Errorf("Now = %+v; want the backup card saying %q", snap.Now, why)
		}
		if l := ReadLast(backups, day); l.OK || l.Files != 0 || !strings.Contains(l.Restore, why) {
			t.Errorf("health: %+v", l)
		}
	}
	plain := t.TempDir()
	failed("the hub has no key", plain, nil)
	if _, err := os.Stat(filepath.Join(plain, "files")); !os.IsNotExist(err) {
		t.Error("files were copied without a key")
	}

	// A damaged file never replaces its good copy.
	backups := t.TempDir()
	if err := Sweep(f, path, backups, key, day); err != nil {
		t.Fatal(err)
	}
	if snap, _ := f.Snapshot(); len(snap.Now) != 0 {
		t.Errorf("a good night left the card: %+v", snap.Now)
	}
	os.WriteFile(filepath.Join(filepath.Dir(path), "files", name), []byte("a photo, damaged"), 0o600)
	failed("damaged on the hub", backups, key)
	if err := openCopy(filepath.Join(backups, "files"), name, key, io.Discard); err != nil {
		t.Errorf("the good copy is gone: %v", err)
	}
}

func TestALargeFileTakesLittleMemory(t *testing.T) {
	_, path := hub(t)
	keep(t, path, make([]byte, 50<<20))
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if _, err := keepFiles(path, t.TempDir(), key, day); err != nil { // seals it and opens it again
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 4 {
		t.Errorf("a 50 MB file took %d MB of memory", mb)
	}
}
