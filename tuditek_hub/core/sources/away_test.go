package sources

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/cards"
)

// hubserver-006: the PC's key is called pc-utilties and its app says "pc". Its cards arrive, a tap on one of them reaches
// it, and a tap while it is away is not answered "done".
func TestAPCWhoseKeyHasAnotherName(t *testing.T) {
	now := time.UnixMilli(1765900060000)
	mux, m := deviceHub(t, now)
	m.now = func() time.Time { return now }
	m.Caller = func(r *http.Request) (string, bool) { return "pc-utilties", auth.Bearer(r) == pcKey }
	n := 0
	tap := func(args string) string {
		n++
		return keyed(mux, phoneKey, "POST", "/v1/actions", `{"key":"k`+strconv.Itoa(n)+`","kind":"pc.pause","device":"phone","issuedAt":`+strconv.FormatInt(time.Now().UnixMilli(), 10)+`,"args":`+args+`}`).Body.String()
	}
	pause := `{"device":"pc","job":"torrent","id":"*"}`
	if got := tap(pause); !strings.Contains(got, "the PC is not connected") {
		t.Errorf("a PC never heard from: %s", got)
	}
	post := `{"name":"PC","cards":[{"id":"torrents","kind":"list","lane":"today","title":"Torrents","actions":[{"label":"Pause all","kind":"pc.pause","args":` + pause + `}]}]}`
	if w := keyed(mux, pcKey, "POST", "/v1/sources/pc/cards", post); w.Code != http.StatusNoContent {
		t.Fatalf("cards: %d %s", w.Code, w.Body)
	}
	if w := keyed(mux, "a stranger", "POST", "/v1/sources/pc/cards", post); w.Code != http.StatusForbidden {
		t.Errorf("a caller with no key of its own: %d", w.Code)
	}
	var shown []cards.Card = m.CardSource(now)
	if len(shown) != 1 || len(shown[0].Actions) != 1 {
		t.Fatalf("cards: %+v", shown)
	}
	if got := tap(string(shown[0].Actions[0].Args)); !strings.Contains(got, `"done"`) {
		t.Errorf("the card's own button: %s", got)
	}
	var queue []handout
	json.Unmarshal(keyed(mux, pcKey, "GET", "/v1/actions/pending?device=pc", "").Body.Bytes(), &queue)
	if len(queue) != 1 || queue[0].Kind != "pc.pause" {
		t.Fatalf("the PC was handed %+v", queue)
	}
	if w := keyed(mux, pcKey, "POST", "/v1/actions/pending/"+queue[0].ID, `{"status":"done"}`); w.Code != http.StatusNoContent {
		t.Errorf("result: %d %s", w.Code, w.Body)
	}
	now = now.Add(31 * time.Second)
	if got := tap(string(shown[0].Actions[0].Args)); !strings.Contains(got, "the PC is not connected") {
		t.Errorf("a PC gone for 31 s: %s", got)
	}
}
