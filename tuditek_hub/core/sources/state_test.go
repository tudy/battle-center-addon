package sources

import (
	"net/http"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
)

// VF14: a PC that posts every 5 seconds all day leaves no history, however long it goes on, and a restart forgets nothing a person sees.
func TestADayOfPostsLeavesNoHistory(t *testing.T) {
	t0 := time.Date(2027, 1, 2, 0, 0, 0, 0, time.Local)
	mux, _, _, m := setup(t, t0)
	last := t0
	for at := t0; at.Before(t0.Add(24 * time.Hour)); at = at.Add(5 * time.Second) {
		m.now, last = func() time.Time { return at }, at
		if w := call(mux, "POST", "/v1/sources/pc/cards", `{"name":"PC","cards":[{"id":"stats","kind":"control","lane":"log","title":"CPU 23%"}]}`); w.Code != http.StatusNoContent {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	if cs, seq, err := m.s.Since(0); err != nil || len(cs) != 0 || seq != 0 {
		t.Errorf("a day of posts put %d rows in the change log (seq %d, %v)", len(cs), seq, err)
	}
	if kept, err := m.s.States(savedCards); err != nil || len(kept) != 1 {
		t.Errorf("%d kept posts, %v; want the one newest", len(kept), err)
	}

	again := New(m.s, feed.New(m.s, cards.NewRegistry()))
	if got := again.CardSource(last.Add(time.Second)); len(got) != 1 || got[0].ID != "src:pc:stats" {
		t.Errorf("right after a restart: %+v", got)
	}
	if got := again.CardSource(last.Add(time.Hour)); len(got) != 1 || got[0].Title != "PC is offline" || got[0].Body != "Last heard at 23:59" {
		t.Errorf("an hour later: %+v", got)
	}
}
