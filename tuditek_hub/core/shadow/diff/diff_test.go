package diff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
)

type fakeSource struct{ cb func(mirror.Line) }

func (f *fakeSource) Entities() ([]mirror.Entity, bool, int64) { return nil, false, 0 }
func (f *fakeSource) TimeZone() *time.Location                 { return time.UTC }
func (f *fakeSource) Subscribe(cb func(mirror.Line))           { f.cb = cb }

type fakePoster struct {
	posts  []cards.Card
	clears []string
}

func (p *fakePoster) Post(c cards.Card) error { p.posts = append(p.posts, c); return nil }
func (p *fakePoster) Clear(id string) error   { p.clears = append(p.clears, id); return nil }

func TestRecordKeepsOnlyDisagreements(t *testing.T) {
	l := NewLog()
	l.Record(1, []string{"air"}, []string{"air"})
	if got := l.Since(0); len(got) != 0 {
		t.Fatalf("agreeing sides kept %v, want nothing", got)
	}
	l.Record(2, []string{"air"}, []string{"air", "fight"})
	got := l.Since(0)
	want := []Difference{{ID: "fight", Live: false, Candidate: true, Last: 2}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestSinceFiltersByLastSeen(t *testing.T) {
	l := NewLog()
	l.Record(100, nil, []string{"x"})
	if got := l.Since(200); len(got) != 0 {
		t.Fatalf("Since(200) = %v, want nothing (seen at 100)", got)
	}
	if got := l.Since(50); len(got) != 1 {
		t.Fatalf("Since(50) = %v, want one difference", got)
	}
}

func TestWatchPostsOnceWhileTheDayIsUnchanged(t *testing.T) {
	src := &fakeSource{}
	p := &fakePoster{}
	live := func([]mirror.Entity, string) []string { return nil }
	candidate := func(_ []mirror.Entity, local string) []string {
		if local == "21:00" {
			return []string{"fight"}
		}
		return nil
	}
	Watch(src, live, candidate, NewLog(), p)

	now := time.Now().UnixMilli()
	src.cb(mirror.Line{T: now, Local: "09:00"})
	if len(p.posts) != 0 {
		t.Fatalf("no difference yet, but %d posts", len(p.posts))
	}
	src.cb(mirror.Line{T: now, Local: "21:00"})
	src.cb(mirror.Line{T: now, Local: "21:01"}) // the difference is still in today's log: no second post
	if len(p.posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(p.posts))
	}
	c := p.posts[0]
	if c.ID != CardID || c.Kind != cards.KindMessage || c.Lane != cards.LaneToday {
		t.Fatalf("card = %+v, want a message in Today with id %s", c, CardID)
	}
	if err := c.Check(); err != nil {
		t.Fatalf("card does not pass the feed check: %v", err)
	}
	if c.Items[0].Label != "fight" || c.Items[0].Value != "New rules would show it" {
		t.Fatalf("item = %+v", c.Items[0])
	}
}

func TestRoutesListsToday(t *testing.T) {
	l := NewLog()
	l.Record(time.Now().UnixMilli(), nil, []string{"fight"})
	l.Record(1, nil, []string{"old"}) // last week's difference is not today's
	mux := http.NewServeMux()
	Routes(mux, l, func() *time.Location { return time.UTC })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/shadow/diff", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var body struct {
		Differences []Difference `json:"differences"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Differences) != 1 || body.Differences[0].ID != "fight" {
		t.Fatalf("differences = %+v, want only fight", body.Differences)
	}
}
