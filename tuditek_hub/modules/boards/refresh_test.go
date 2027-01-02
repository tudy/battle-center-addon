package boards

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	reg "github.com/tudy/tuditek-hub/boards"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
)

func init() {
	reg.Register(reg.Script{Slug: "t-ok", Hosts: []string{}, Refresh: func(_ context.Context, in reg.Input) (reg.Output, error) {
		return reg.Output{Complete: true, Rows: []reg.OutputRow{{Key: "a", Cells: map[string]any{"Name": "Alpha"}}}}, nil
	}})
	reg.Register(reg.Script{Slug: "t-gone", Hosts: []string{}, Refresh: func(context.Context, reg.Input) (reg.Output, error) {
		return reg.Output{Complete: true}, nil
	}})
	reg.Register(reg.Script{Slug: "t-bad", Hosts: []string{}, Refresh: func(context.Context, reg.Input) (reg.Output, error) {
		return reg.Output{}, errors.New("fetch https://api.example.test/x?token=s3cret failed\nsecond line")
	}})
}

// makeBoard saves a board with one text column and returns its id.
func makeBoard(t *testing.T, s *store.Store, slug, kind, script string) string {
	t.Helper()
	b := boardRec{ID: newID(), Name: "Test " + slug, Slug: slug, Kind: kind, View: "table", Owner: householdOwner}
	if script != "" {
		b.Refresh = &Refresh{Script: script, EveryMinutes: 30}
	}
	cols, err := newColumns([]Column{{Name: "Name", Type: "text"}}, b.ID, householdOwner, false)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := boardChanges([]boardRec{b}, cols, nil)
	if err == nil {
		_, err = s.Add(cs)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.ID
}

func statusOfBoard(t *testing.T, s *store.Store, id string) Status {
	t.Helper()
	sn, err := read(s, sync.Viewer{Household: true})
	if err != nil {
		t.Fatal(err)
	}
	st := sn.statusOf(id)
	if st == nil {
		t.Fatal("no status")
	}
	return *st
}

func TestGoodRunWritesRowsAndStatus(t *testing.T) {
	_, s := newHub(t)
	id := makeBoard(t, s, "good", "data", "t-ok")
	if err := runBoard(s, nil, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	st := statusOfBoard(t, s, id)
	if !st.OK || st.Running || st.Added != 1 || st.LastOkAt == 0 {
		t.Fatalf("status: %+v", st)
	}
	sn, _ := read(s, sync.Viewer{Household: true})
	if n := len(sn.rowsOf(id)); n != 1 {
		t.Fatalf("rows: want 1, got %d", n)
	}
}

// A failed run is ok false, with the error in plain words and no address or token in it.
func TestFailedRunRemovesAddressesFromDetail(t *testing.T) {
	_, s := newHub(t)
	id := makeBoard(t, s, "bad", "data", "t-bad")
	if err := runBoard(s, nil, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	st := statusOfBoard(t, s, id)
	if st.OK || st.Detail == "" {
		t.Fatalf("want a failed run with detail: %+v", st)
	}
	if strings.Contains(st.Detail, "s3cret") || strings.Contains(st.Detail, "api.example.test") || strings.Contains(st.Detail, "\n") {
		t.Fatalf("detail leaks or spans lines: %q", st.Detail)
	}
}

func TestRunNowIsRefusedWhileRunning(t *testing.T) {
	mux, s := newHub(t)
	id := makeBoard(t, s, "busy", "data", "t-ok")
	if !acquire(id) {
		t.Fatal("setup: could not take the busy slot")
	}
	defer release(id)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/boards/"+id+"/refresh", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d", rec.Code)
	}
}

func TestSweepRunsDueBoards(t *testing.T) {
	_, s := newHub(t)
	id := makeBoard(t, s, "due", "data", "t-ok")
	if err := Sweep(s, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if st := statusOfBoard(t, s, id); st.LastRunAt == 0 || !st.OK {
		t.Fatalf("sweep should have run the due board: %+v", st)
	}
}

func TestCustomPageServesWithItsPolicy(t *testing.T) {
	mux, s := newHub(t)
	makeBoard(t, s, "example", "page", "")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/boards/example/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Sample custom page") {
		t.Fatalf("page: %d %q", rec.Code, rec.Body.String())
	}
	if csp := rec.Header().Get("Content-Security-Policy"); csp != cspPage {
		t.Fatalf("csp: %q", csp)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/boards/nope/", nil))
	if rec.Code != 404 {
		t.Fatalf("unknown slug: want 404, got %d", rec.Code)
	}
}

// Opening a board that is due starts its run in the background.
func TestOpeningADueBoardStartsARun(t *testing.T) {
	mux, s := newHub(t)
	id := makeBoard(t, s, "opened", "data", "t-ok")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/boards/"+id, nil))
	if rec.Code != 200 {
		t.Fatalf("open: %d", rec.Code)
	}
	// Wait for the background run to finish (busy released), up to 10 s, returning as soon as it is done.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		sn, _ := read(s, sync.Viewer{Household: true})
		if st := sn.statusOf(id); st != nil && st.LastRunAt != 0 && !st.Running && !isBusy(id) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("opening a due board did not start its run within 10 s")
}

// A run that only removes a row still moves its board's updatedAt: the delete names its board.
func TestRemovedRowNamesItsBoard(t *testing.T) {
	_, s := newHub(t)
	id := makeBoard(t, s, "gone", "data", "t-gone")
	key := "k"
	c, err := change("board_rows", "r1", rowRec{Row: Row{ID: "r1", Source: "refresh", Key: &key}, BoardID: id, Owner: householdOwner})
	if err != nil {
		t.Fatal(err)
	}
	c.UpdatedAt = 1
	if _, err := s.Add([]store.Change{c}); err != nil {
		t.Fatal(err)
	}
	if err := runBoard(s, nil, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	cs, _ := s.Latest("board_rows")
	sn := snap{changed: map[string]int64{}}
	sn.touch(cs[0])
	if !cs[0].Deleted || sn.changed[id] != cs[0].UpdatedAt {
		t.Fatalf("the removed row does not name its board: %+v", cs[0])
	}
}

// A phone that changes a row the refresh made sends it with its key, so the next refresh fills that row and adds no second one.
func TestARowEditedOnThePhoneIsNotDoubledByARefresh(t *testing.T) {
	_, s := newHub(t)
	id := makeBoard(t, s, "edited", "data", "t-ok")
	if err := runBoard(s, nil, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Latest("board_rows")
	if len(before) == 0 {
		t.Fatal("setup: the refresh made no row")
	}
	for _, c := range before { // the phone's own edit: the same row, later
		c.UpdatedAt, c.DeviceID = time.Now().UnixMilli()+1, "phone"
		if _, err := s.Add([]store.Change{c}); err != nil {
			t.Fatal(err)
		}
	}
	if err := runBoard(s, nil, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	if after, _ := s.Latest("board_rows"); len(after) != len(before) {
		t.Fatalf("%d rows after the refresh, want %d", len(after), len(before))
	}
}
