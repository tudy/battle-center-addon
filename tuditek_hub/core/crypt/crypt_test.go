package crypt

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
)

func key(t *testing.T) []byte {
	t.Helper()
	k, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpenRoundTrip(t *testing.T) {
	k := key(t)
	blob, err := Seal(k, []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if !IsSealed(blob) || bytes.Contains(blob, []byte("hello")) {
		t.Fatal("blob is not sealed or shows the plain text")
	}
	got, err := Open(k, blob)
	if err != nil || string(got) != "hello" {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestWrongKeyAndTamperFail(t *testing.T) {
	k := key(t)
	blob, _ := Seal(k, []byte("hello"))
	if _, err := Open(key(t), blob); err != ErrWrongKey {
		t.Fatalf("wrong key: %v", err)
	}
	blob[len(blob)-1] ^= 1
	if _, err := Open(k, blob); err != ErrWrongKey {
		t.Fatalf("tampered: %v", err)
	}
}

func TestLoadKeyRefusesDataFolder(t *testing.T) {
	data := t.TempDir()
	k := key(t)
	inside := filepath.Join(data, "key.txt")
	if err := SaveKey(inside, k); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKey(inside, data); err == nil || !strings.Contains(err.Error(), "inside the data folder") {
		t.Fatalf("key beside the data was accepted: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "key.txt")
	SaveKey(outside, k)
	got, err := LoadKey(outside, data)
	if err != nil || !bytes.Equal(got, k) {
		t.Fatalf("key outside not loaded: %v", err)
	}
}

func TestMigrateEncryptsStoreAndRestoresWithKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sync.db")
	s, err := store.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	title := "Pay the water bill"
	s.Add([]store.Change{{Table: "tasks", ID: "a", UpdatedAt: 1, DeviceID: "p", Data: json.RawMessage(`{"title":"` + title + `"}`)}})
	s.Close()
	k := key(t)

	migrated, err := Migrate(path, k)
	if err != nil || !migrated {
		t.Fatalf("migrate: %v %v", migrated, err)
	}
	disk, _ := os.ReadFile(path)
	if bytes.Contains(disk, []byte(title)) || strings.HasPrefix(string(disk), "SQLite format 3") {
		t.Fatal("file on disk still readable")
	}
	if _, err := os.Stat(path + ".plain-copy"); !os.IsNotExist(err) {
		t.Fatal("plain copy left on disk")
	}

	plain, err := ReadFile(path, k)
	if err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(dir, "restored.db")
	os.WriteFile(restored, plain, 0o600)
	r, err := store.OpenStore(restored)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	rows, _ := r.Tasks()
	if len(rows) != 1 || !strings.Contains(string(rows[0]), title) {
		t.Fatalf("restored rows %v", rows)
	}
	if _, err := ReadFile(path, key(t)); err == nil {
		t.Fatal("restore worked without the key")
	}
}

func TestMigrateIsIdempotentAndSkipsMissingFile(t *testing.T) {
	dir := t.TempDir()
	k := key(t)
	if m, err := Migrate(filepath.Join(dir, "none.db"), k); err != nil || m {
		t.Fatalf("missing file: %v %v", m, err)
	}
	path := filepath.Join(dir, "sync.db")
	os.WriteFile(path, []byte("plain data"), 0o600)
	Migrate(path, k)
	if m, err := Migrate(path, k); err != nil || m {
		t.Fatalf("second run: %v %v", m, err)
	}
	if got, _ := ReadFile(path, k); string(got) != "plain data" {
		t.Fatalf("data changed: %q", got)
	}
}
