package actions

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
)

func TestRunTwiceGivesDoneThenDuplicate(t *testing.T) {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runs := 0
	reg := NewRegistry()
	reg.Register("light", "hub", true, func(json.RawMessage) error { runs++; return nil })
	d := Routes(http.NewServeMux(), s, reg)
	d.now = func() time.Time { return t0 }
	now := t0.UnixMilli()

	if st, _, err := d.Run("k1", "light", json.RawMessage(`{}`), now, "hub"); err != nil || st != "done" {
		t.Fatalf("first run: %q %v", st, err)
	}
	if st, _, err := d.Run("k1", "light", json.RawMessage(`{}`), now, "hub"); err != nil || st != "duplicate" {
		t.Fatalf("second run: %q %v", st, err)
	}
	if runs != 1 {
		t.Fatalf("the action ran %d times, want 1", runs)
	}
}
