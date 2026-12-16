package feed

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/store"
)

var t0 = time.UnixMilli(1_800_000_000_000)

// setup returns a feed on a temp store with a fixed clock, and the mux that cmd/hub serves.
func setup(t *testing.T) (*Feed, *http.ServeMux) {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	reg := cards.NewRegistry()
	f := New(s, reg)
	f.now = func() time.Time { return t0 }
	mux := http.NewServeMux()
	Routes(mux, f)
	return f, mux
}

func card(id, lane string, at int64) cards.Card {
	return cards.Card{ID: id, Kind: cards.KindList, Lane: lane, Title: id, UpdatedAt: at}
}

func ids(cs []cards.Card) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

func TestPostSortsIntoLanes(t *testing.T) {
	f, _ := setup(t)
	for _, c := range []cards.Card{card("n", cards.LaneNow, 1), card("t", cards.LaneToday, 2), card("l", cards.LaneLog, 3)} {
		if err := f.Post(c); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := f.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(ids(snap.Now), ids(snap.Today), ids(snap.Log)) != "[n] [t] [l]" {
		t.Fatalf("lanes wrong: now %v today %v log %v", ids(snap.Now), ids(snap.Today), ids(snap.Log))
	}
}

func TestPostRefusesBadCard(t *testing.T) {
	f, _ := setup(t)
	if err := f.Post(cards.Card{ID: "x", Kind: "table", Lane: cards.LaneNow}); err == nil {
		t.Fatal("want a refused card")
	}
}

func TestClearRemovesFromEveryLane(t *testing.T) {
	f, _ := setup(t)
	f.Post(card("n", cards.LaneNow, 1))
	f.Clear("n")
	snap, _ := f.Snapshot()
	if len(snap.Now) != 0 {
		t.Fatalf("cleared item still shown: %v", ids(snap.Now))
	}
}

func TestDoneClearsEverywhereAndRepostShowsAgain(t *testing.T) {
	f, _ := setup(t)
	f.Post(card("n", cards.LaneNow, t0.UnixMilli()))
	f.now = func() time.Time { return t0.Add(time.Second) }
	f.Done("n")
	snap, _ := f.Snapshot()
	if len(snap.Now) != 0 {
		t.Fatal("done item still in Now")
	}
	// A newer post of the same id is a new item and shows again.
	f.Post(card("n", cards.LaneNow, t0.UnixMilli()+2000))
	snap, _ = f.Snapshot()
	if len(snap.Now) != 1 {
		t.Fatalf("repost after done should show, got %v", ids(snap.Now))
	}
}

func TestLogKeepsNewest200(t *testing.T) {
	f, _ := setup(t)
	for i := 0; i < 205; i++ {
		f.Post(card(fmt.Sprintf("l%03d", i), cards.LaneLog, int64(i+1)))
	}
	snap, _ := f.Snapshot()
	if len(snap.Log) != 200 || snap.Log[0].ID != "l204" {
		t.Fatalf("want 200 newest first, got %d starting %s", len(snap.Log), snap.Log[0].ID)
	}
}

func TestRoutes(t *testing.T) {
	f, mux := setup(t)
	f.Post(card("n", cards.LaneNow, 1))
	f.reg.Register(func(now time.Time) []cards.Card {
		return []cards.Card{{ID: "pc", Kind: cards.KindChart, Lane: cards.LaneToday}}
	})

	get := httptest.NewRecorder()
	mux.ServeHTTP(get, httptest.NewRequest("GET", "/v1/feed", nil))
	var snap struct {
		Now []cards.Card `json:"now"`
		Log []cards.Card `json:"log"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &snap); err != nil || len(snap.Now) != 1 || snap.Log == nil {
		t.Fatalf("GET /v1/feed: %v %s", err, get.Body.String())
	}

	done := httptest.NewRecorder()
	mux.ServeHTTP(done, httptest.NewRequest("POST", "/v1/feed/n/done", nil))
	if done.Code != http.StatusNoContent {
		t.Fatalf("done: want 204, got %d", done.Code)
	}

	cs := httptest.NewRecorder()
	mux.ServeHTTP(cs, httptest.NewRequest("GET", "/v1/cards", nil))
	if cs.Code != 200 || !json.Valid(cs.Body.Bytes()) || !strings.Contains(cs.Body.String(), `"id":"pc"`) {
		t.Fatalf("GET /v1/cards: %d %s", cs.Code, cs.Body.String())
	}
}

func TestBadRowIsSkippedNotFatal(t *testing.T) {
	f, _ := setup(t)
	f.Post(card("ok", cards.LaneNow, 1))
	// A device writes a row that is valid JSON but not a card.
	if _, err := f.s.Add([]store.Change{{Table: itemTable, ID: "junk", UpdatedAt: 9, DeviceID: "phone", Data: []byte(`"oops"`)}}); err != nil {
		t.Fatal(err)
	}
	snap, err := f.Snapshot()
	if err != nil {
		t.Fatalf("a bad row must not fail the feed: %v", err)
	}
	if fmt.Sprint(ids(snap.Now)) != "[ok]" {
		t.Fatalf("want only the good card, got %v", ids(snap.Now))
	}
}

func TestDeviceClockCannotHideOrMarkUntrusted(t *testing.T) {
	f, _ := setup(t)
	f.Post(card("n", cards.LaneNow, 1))
	// A phone writes a Done dated far in the future. It has no version, so it must not hide the item.
	if _, err := f.s.Add([]store.Change{{Table: doneTable, ID: "n", UpdatedAt: 1 << 60, DeviceID: "phone"}}); err != nil {
		t.Fatal(err)
	}
	snap, _ := f.Snapshot()
	if len(snap.Now) != 1 || snap.Now[0].Untrusted {
		t.Fatalf("hub card should show and be trusted, got %+v", snap.Now)
	}
	// A card a device wrote through sync is shown, marked untrusted.
	data := []byte(`{"id":"d","kind":"message","lane":"now","title":"from phone"}`)
	f.s.Add([]store.Change{{Table: itemTable, ID: "d", UpdatedAt: 5, DeviceID: "phone", Data: data}})
	snap, _ = f.Snapshot()
	var got *cards.Card
	for i := range snap.Now {
		if snap.Now[i].ID == "d" {
			got = &snap.Now[i]
		}
	}
	if got == nil || !got.Untrusted {
		t.Fatalf("device card must show marked untrusted, got %+v", snap.Now)
	}
}

func TestSameMillisecondWritesBothKept(t *testing.T) {
	f, _ := setup(t) // the clock never moves
	f.Post(card("n", cards.LaneNow, 0))
	f.Clear("n")
	snap, _ := f.Snapshot()
	if len(snap.Now) != 0 {
		t.Fatal("clear in the same millisecond as a post was lost")
	}
	f.Post(card("n", cards.LaneNow, 0))
	snap, _ = f.Snapshot()
	if len(snap.Now) != 1 {
		t.Fatal("post after clear in the same millisecond was lost")
	}
}
