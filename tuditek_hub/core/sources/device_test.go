package sources

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
	hubsync "github.com/tudy/tuditek-hub/core/sync"
)

// HB21: a device key acts only as the device it was enrolled as.
const (
	phoneKey = "phone-key"
	pcKey    = "pc-key"
)

// deviceHub is the hub with the actions door and the PC module, each told which device a key belongs to.
func deviceHub(t *testing.T, t0 time.Time) (*http.ServeMux, *Sources) {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	cr := cards.NewRegistry()
	f := feed.New(s, cr)
	reg := actions.NewRegistry()
	m := New(s, f)
	m.now = func() time.Time { return t0 }
	m.Register(reg, cr)
	keys := map[string]string{phoneKey: "phone", pcKey: "pc"}
	m.Caller = func(r *http.Request) (string, bool) {
		name, ok := keys[auth.Bearer(r)]
		return name, ok
	}
	mux := http.NewServeMux()
	door := actions.Routes(mux, s, reg)
	door.Caller = m.Caller
	m.Routes(mux)
	return mux, m
}

func keyed(mux *http.ServeMux, key, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func TestDeviceKeysReachOnlyTheirOwnQueueAndCards(t *testing.T) {
	t0 := time.UnixMilli(1765900060000)
	mux, m := deviceHub(t, t0)
	cards := `{"name":"PC","cards":[{"id":"renders","kind":"message","lane":"today","title":"Renders"}]}`

	// VF19: the key says who a device is, whatever it calls itself. So the phone's post is the phone's, never the PC's.
	if w := keyed(mux, pcKey, "POST", "/v1/sources/pc/cards", cards); w.Code != http.StatusNoContent {
		t.Fatalf("PC could not post its cards: %d %s", w.Code, w.Body)
	}
	pcCards := m.posts["pc"]
	keyed(mux, phoneKey, "POST", "/v1/sources/pc/cards", strings.ReplaceAll(cards, "Renders", "Forged"))
	if got := m.posts["pc"]; !reflect.DeepEqual(got, pcCards) {
		t.Fatalf("the phone's key changed the PC's cards: %+v", got)
	}

	// The phone's key cannot read the PC's queue, and asking does not take the action away from the PC (below).
	waiting := `{"key":"hb21-0","kind":"pc.volume","args":{"device":"pc","mute":false},"issuedAt":` + strconv.FormatInt(time.Now().UnixMilli(), 10) + `}`
	if w := keyed(mux, phoneKey, "POST", "/v1/actions", waiting); !strings.Contains(w.Body.String(), `"done"`) {
		t.Fatalf("no action to look for: %d %s", w.Code, w.Body)
	}
	if w := keyed(mux, phoneKey, "GET", "/v1/actions/pending?device=pc", ""); strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("phone read the PC's queue: %d %s", w.Code, w.Body)
	}
	if w := keyed(mux, pcKey, "GET", "/v1/actions/pending?device=pc", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"pc.volume"`) {
		t.Fatalf("PC could not read its queue: %d %s", w.Code, w.Body)
	}

	// A phone tap for the PC is queued under the PC; the phone cannot answer it, the PC can.
	tap := `{"key":"hb21-1","kind":"pc.volume","args":{"device":"pc","mute":true},"issuedAt":` + strconv.FormatInt(time.Now().UnixMilli(), 10) + `,"device":"pc"}`
	if w := keyed(mux, phoneKey, "POST", "/v1/actions", tap); w.Code != http.StatusForbidden {
		t.Fatalf("a mismatched device ran: %d %s", w.Code, w.Body)
	}
	tap = `{"key":"hb21-2","kind":"pc.volume","args":{"device":"pc","mute":true},"issuedAt":` + strconv.FormatInt(time.Now().UnixMilli(), 10) + `,"device":""}`
	if w := keyed(mux, phoneKey, "POST", "/v1/actions", tap); w.Code != http.StatusOK {
		t.Fatalf("a tap with no device was refused: %d %s", w.Code, w.Body)
	}
	var queue []handout
	json.Unmarshal(keyed(mux, pcKey, "GET", "/v1/actions/pending?device=pc", "").Body.Bytes(), &queue)
	if len(queue) != 1 {
		t.Fatalf("want one queued action for the PC, got %+v", queue)
	}
	id := "/v1/actions/pending/" + queue[0].ID
	done := `{"status":"done"}`
	if w := keyed(mux, phoneKey, "POST", id, done); w.Code != http.StatusForbidden {
		t.Fatalf("phone answered the PC's action: %d", w.Code)
	}
	if w := keyed(mux, pcKey, "POST", id, done); w.Code != http.StatusNoContent {
		t.Fatalf("PC could not answer its own action: %d %s", w.Code, w.Body)
	}
}

func TestMismatchedBodyDeviceRunsNothing(t *testing.T) {
	t0 := time.UnixMilli(1765900070000)
	mux, _ := deviceHub(t, t0)
	tap := `{"key":"hb21-3","kind":"pc.pause","args":{"device":"pc"},"issuedAt":` + strconv.FormatInt(time.Now().UnixMilli(), 10) + `,"device":"pc"}`
	if w := keyed(mux, phoneKey, "POST", "/v1/actions", tap); w.Code != http.StatusForbidden || w.Body.String() != "device does not match its key\n" {
		t.Fatalf("want 403 device does not match, got %d %q", w.Code, w.Body)
	}
	var queue []handout
	json.Unmarshal(keyed(mux, pcKey, "GET", "/v1/actions/pending?device=pc", "").Body.Bytes(), &queue)
	if len(queue) != 0 {
		t.Fatalf("a refused tap queued work: %+v", queue)
	}
}

// A device's sync batch cannot write the PC queue or cards: only the hub's own door writes them.
func TestSyncBatchCannotWritePCQueue(t *testing.T) {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	mux := http.NewServeMux()
	hubsync.Routes(mux, s, "shared", "", nil, nil)
	for _, table := range []string{"pc_queue", "source_cards"} {
		body := `{"changes":[{"table":"` + table + `","id":"x1","updatedAt":1765900080000,"deviceId":"phone","data":{"id":"x1","device":"pc","kind":"pc.pause","args":{"device":"pc"},"status":"queued"}}]}`
		req := httptest.NewRequest("POST", "/v1/changes", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer shared")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("sync wrote %s: %d %s", table, w.Code, w.Body)
		}
	}
}

// VG1: a magnet shared to the hub is a pc.torrent.add for the PC that posted last.
func TestTorrentGoesToThePCThatPostedLast(t *testing.T) {
	now := time.Now()
	mux, m := deviceHub(t, now)
	m.now = func() time.Time { return now }
	magnet := "magnet:?xt=urn:btih:c12fe1c06bba254a9dc9f519b335aa7c1367a88a"
	if err := m.Torrent(magnet); err == nil || err.Error() != "the PC is not connected" {
		t.Errorf("no PC has ever posted: %v", err)
	}
	keyed(mux, pcKey, "POST", "/v1/sources/pc/cards", `{"name":"PC","cards":[]}`)
	if err := m.Torrent("magnet:?xt=urn:btih:short"); err == nil {
		t.Error("a broken magnet was queued")
	}
	if err := m.Torrent(magnet); err != nil {
		t.Fatal(err)
	}
	if got := keyed(mux, pcKey, "GET", "/v1/actions/pending?device=pc", "").Body.String(); strings.Count(got, `"pc.torrent.add"`) != 1 || !strings.Contains(got, magnet) {
		t.Errorf("the PC's queue: %s", got)
	}
	now = now.Add(time.Minute)
	if err := m.Torrent(magnet); err == nil || err.Error() != "the PC is not connected" {
		t.Errorf("the PC is off: %v", err)
	}
}
