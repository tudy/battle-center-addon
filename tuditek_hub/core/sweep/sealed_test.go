package sweep

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/tudy/tuditek-hub/core/crypt"
	"github.com/tudy/tuditek-hub/core/store"
)

const marker = "plain-marker-42"

func TestSealedBackupHasNoPlainText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sync.db")
	s, err := store.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.Add([]store.Change{{Table: "tasks", ID: marker, UpdatedAt: 1, DeviceID: "dev-marker"}}); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	if err := Check(path, dir, key, day); err != nil {
		t.Fatalf("Check: %v", err)
	}
	blob, err := os.ReadFile(filepath.Join(dir, "sync-2026-12-15.sealed"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, []byte(marker)) || bytes.Contains(blob, []byte("SQLite format")) {
		t.Fatal("sealed backup holds plain store text")
	}
	if !bytes.HasPrefix(blob, []byte(fileMagic)) {
		t.Fatal("backup is not sealed by the hub")
	}
	if _, err := os.Stat(filepath.Join(dir, "sync-2026-12-15.sealed.new")); !os.IsNotExist(err) {
		t.Fatal("a temp file was left next to the backup")
	}
}

func TestSealedBackupRestoresOnlyWithTheKey(t *testing.T) {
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

	dir := t.TempDir()
	if err := Check(path, dir, key, day); err != nil {
		t.Fatalf("Check: %v", err)
	}
	backup := filepath.Join(dir, "sync-2026-12-15.sealed")
	n, err := countSealed(backup, key)
	if err != nil || n != 2 {
		t.Fatalf("restore with key: rows=%d err=%v; want 2 rows", n, err)
	}
	other, _ := crypt.NewKey()
	if _, err := countSealed(backup, other); err == nil {
		t.Fatal("restore with a wrong key passed; want an error")
	}
}
