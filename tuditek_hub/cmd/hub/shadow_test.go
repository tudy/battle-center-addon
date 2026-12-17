package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/shadow/diff"
	"github.com/tudy/tuditek-hub/modules/home"
)

// dayLines reads the house recording of one day (testdata/day.jsonl) and moves it to end now, so "today" holds it.
func dayLines(t *testing.T) []mirror.Line {
	f, err := os.Open(filepath.Join("testdata", "day.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var recs []home.Rec
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r home.Rec
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, r)
	}
	shift := time.Now().UnixMilli() - recs[len(recs)-1].T
	out := make([]mirror.Line, 0, len(recs))
	for _, r := range recs {
		out = append(out, mirror.Line{Type: r.Type, T: r.T + shift, Local: r.Local, States: r.States, EntityID: r.EntityID, State: r.State, Attributes: r.Attributes})
	}
	return out
}

type daySource struct {
	cb   func(mirror.Line)
	ents map[string]mirror.Entity
}

func (s *daySource) Entities() ([]mirror.Entity, bool, int64) {
	out := make([]mirror.Entity, 0, len(s.ents))
	for _, e := range s.ents {
		out = append(out, e)
	}
	return out, false, 0
}
func (s *daySource) TimeZone() *time.Location       { return time.UTC }
func (s *daySource) Subscribe(cb func(mirror.Line)) { s.cb = cb }
func (s *daySource) apply(l mirror.Line) {
	switch l.Type {
	case "snapshot":
		s.ents = map[string]mirror.Entity{}
		for _, e := range l.States {
			s.ents[e.EntityID] = e
		}
	case "state":
		if l.State == nil {
			delete(s.ents, l.EntityID)
		} else {
			s.ents[l.EntityID] = mirror.Entity{EntityID: l.EntityID, State: *l.State, Attributes: l.Attributes}
		}
	}
}

type dayPoster struct{ posts, clears []cards.Card }

func (p *dayPoster) Post(c cards.Card) error { p.posts = append(p.posts, c); return nil }
func (p *dayPoster) Clear(id string) error   { return nil }

// The candidate has a PM2.5 threshold 5 µg/m³ higher: it reads each PM2.5 reading 5 lower, so 36 is under its 35.
func candidateHigherThreshold(ents []mirror.Entity, local string) []string {
	moved := make([]mirror.Entity, 0, len(ents))
	for _, e := range ents {
		if e.EntityID == "sensor.master_bedroom_pm_2_5" {
			v, _ := strconv.ParseFloat(e.State, 64)
			e.State = strconv.FormatFloat(v-5, 'f', -1, 64)
		}
		moved = append(moved, e)
	}
	return houseAlerts(moved, local)
}

// The release card: one difference, one message card in Today, on GET /v1/shadow/diff.
func TestReleaseCardOnReplayedDay(t *testing.T) {
	src := &daySource{}
	log := diff.NewLog()
	p := &dayPoster{}
	diff.Watch(src, liveAlerts, candidateHigherThreshold, log, p)
	for _, l := range dayLines(t) {
		src.apply(l)
		src.cb(l)
	}
	if len(p.posts) != 1 {
		t.Fatalf("posts = %d, want 1 release card", len(p.posts))
	}
	if c := p.posts[0]; c.Kind != cards.KindMessage || c.Lane != cards.LaneToday {
		t.Fatalf("card kind %v lane %v, want message in Today", c.Kind, c.Lane)
	}
	mux := http.NewServeMux()
	diff.Routes(mux, log, func() *time.Location { return time.UTC })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/shadow/diff", nil))
	var body struct {
		Differences []diff.Difference `json:"differences"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Differences) != 1 || body.Differences[0].ID != "air" || !body.Differences[0].Live || body.Differences[0].Candidate {
		t.Fatalf("differences = %+v, want one air alert that only live shows", body.Differences)
	}
}

// The release card's route sits behind the same key check as the rest of /v1 on the shadow hub.
func TestShadowDiffNeedsAKey(t *testing.T) {
	data := t.TempDir()
	h, err := newHub(t.Context(), cfg{
		Token:      "setup-token",
		DB:         filepath.Join(data, "sync.db"),
		Devices:    filepath.Join(data, "devices.json"),
		People:     filepath.Join(data, "people.json"),
		Backup:     t.TempDir(),
		Key:        filepath.Join(t.TempDir(), "hub.key"),
		ShadowPort: "8098",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	get := func(bearer string) int {
		req := httptest.NewRequest("GET", "/v1/shadow/diff", nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		h.shadowHandler.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := get(""); code != http.StatusUnauthorized {
		t.Fatalf("no key: %d, want 401", code)
	}
	if code := get("wrong"); code != http.StatusUnauthorized {
		t.Fatalf("wrong key: %d, want 401", code)
	}
	if code := get("setup-token"); code != http.StatusOK {
		t.Fatalf("shared token: %d, want 200", code)
	}
}
