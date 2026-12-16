package feed

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
)

// door returns the action door with notify registered on f's store, the same way cmd/hub wires it.
func door(t *testing.T, f *Feed) *actions.Door {
	reg := actions.NewRegistry()
	RegisterNotify(reg, f)
	return actions.Routes(http.NewServeMux(), f.s, reg)
}

func submit(t *testing.T, d *actions.Door, key, args string) string {
	status, err := d.Submit(key, "notify", json.RawMessage(args), time.Now().UnixMilli(), "phone")
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func TestNotifyPostsIntoLane(t *testing.T) {
	f, _ := setup(t)
	d := door(t, f)
	if got := submit(t, d, "k1", `{"text":"Vitamins done","lane":"today"}`); got != "done" {
		t.Fatalf("today: want done, got %s", got)
	}
	if got := submit(t, d, "k2", `{"text":"Door open","lane":"now"}`); got != "done" {
		t.Fatalf("now: want done, got %s", got)
	}
	snap, err := f.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Today) != 1 || snap.Today[0].Title != "Vitamins done" || !strings.HasPrefix(snap.Today[0].ID, "notify:today:") {
		t.Fatalf("today lane wrong: %+v", snap.Today)
	}
	if len(snap.Now) != 1 || snap.Now[0].Title != "Door open" || !strings.HasPrefix(snap.Now[0].ID, "notify:now:") {
		t.Fatalf("now lane wrong: %+v", snap.Now)
	}
}

func TestNotifyRefusesBadArgs(t *testing.T) {
	f, _ := setup(t)
	d := door(t, f)
	bad := []string{
		`{}`,
		`{"text":"","lane":"now"}`,
		`{"text":"   ","lane":"now"}`,
		`{"text":"x","lane":"log"}`,
		`{"text":"x"}`,
		`{"text":"` + strings.Repeat("a", 281) + `","lane":"now"}`,
		`"just a string"`,
	}
	for i, b := range bad {
		if got := submit(t, d, "bad"+string(rune('a'+i)), b); got != "refused" {
			t.Fatalf("want refused for %s, got %s", b, got)
		}
	}
	snap, _ := f.Snapshot()
	if len(snap.Now)+len(snap.Today)+len(snap.Log) != 0 {
		t.Fatalf("refused args still posted: %+v", snap)
	}
	if got := submit(t, d, "ok280", `{"text":"`+strings.Repeat("a", 280)+`","lane":"today"}`); got != "done" {
		t.Fatalf("280 characters: want done, got %s", got)
	}
}
