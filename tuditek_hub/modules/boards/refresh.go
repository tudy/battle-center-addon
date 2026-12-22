package boards

// Refresh runs: the daily sweep, the run on open (GET /v1/boards/{id}), the run now (POST .../refresh) and the
// custom page (GET /boards/{slug}/). Rules: rules.go (rules 8 to 11). Contract: contract/boards "Refresh scripts",
// "Custom pages". The scripts themselves are boards/{slug}/ folders, registered by an import below.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	gosync "sync"
	"time"

	reg "github.com/tudy/tuditek-hub/boards"
	_ "github.com/tudy/tuditek-hub/boards/example" // the sample script; each script adds its import here
	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
)

// cspPage is the Content-Security-Policy of a custom page (contract "Custom pages"), exactly.
const cspPage = "default-src 'self'; img-src 'self' https: data:; style-src 'self' 'unsafe-inline'; " +
	"script-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'self'"

// busy marks the boards with a run going in this hub, so two runs never overlap (409 for a run now).
var (
	busyMu gosync.Mutex
	busy   = map[string]bool{}
)

func acquire(id string) bool {
	busyMu.Lock()
	defer busyMu.Unlock()
	if busy[id] {
		return false
	}
	busy[id] = true
	return true
}

func isBusy(id string) bool {
	busyMu.Lock()
	defer busyMu.Unlock()
	return busy[id]
}

func release(id string) {
	busyMu.Lock()
	defer busyMu.Unlock()
	delete(busy, id)
}

var secretish = regexp.MustCompile(`(?i)(https?://|bearer )\S+`)

// detail is why a run failed, in plain words: the first line, addresses and tokens removed, 200 characters at most.
func detail(err error) string {
	line, _, _ := strings.Cut(err.Error(), "\n")
	line = secretish.ReplaceAllString(line, "[removed]")
	if r := []rune(line); len(r) > 200 {
		line = string(r[:200])
	}
	return line
}

func (sn snap) boardByID(id string) *boardRec {
	for i := range sn.boards {
		if sn.boards[i].ID == id {
			return &sn.boards[i]
		}
	}
	return nil
}

func (sn snap) statusOf(id string) *Status {
	if st, ok := sn.statuses[id]; ok {
		return &st
	}
	return nil
}

func putStatus(s *store.Store, id string, st Status) error {
	c, err := change("board_status", id, statusRec{ID: id, Status: st})
	if err != nil {
		return err
	}
	c.UpdatedAt = stamp(id)
	_, err = s.Add([]store.Change{c})
	return err
}

// runBoard runs one board's script now and writes the result: rows (rule 10), the status and the Now card (rule 11).
// It returns an error only when the hub cannot save; a failed script is written as a failed run.
func runBoard(s *store.Store, fd *feed.Feed, id string, now time.Time) error {
	sn, err := read(s, sync.Viewer{Household: true})
	if err != nil {
		return err
	}
	b := sn.boardByID(id)
	if b == nil || b.Refresh == nil {
		return fmt.Errorf("board %s has no refresh script", id)
	}
	prev := Status{}
	if p := sn.statusOf(id); p != nil {
		prev = *p
	}
	ms := now.UnixMilli()
	prev.LastRunAt, prev.Running = ms, true
	if err := putStatus(s, id, prev); err != nil {
		return err
	}

	names := map[string]string{}
	cols := []Column{}
	inCols := []reg.Column{}
	for _, c := range sn.columnsOf(id) {
		names[c.ID] = c.Name
		cols = append(cols, c.Column)
		inCols = append(inCols, reg.Column{ID: c.ID, Name: c.Name, Type: c.Type})
	}
	inRows := []reg.Row{}
	rows := []Row{}
	old := map[string]Row{}
	for _, r := range sn.rowsOf(id) {
		key := ""
		if r.Key != nil {
			key = *r.Key
		}
		named := map[string]any{}
		for cid, v := range r.Cells {
			named[names[cid]] = v
		}
		inRows = append(inRows, reg.Row{Key: key, Cells: named})
		rows = append(rows, r.Row)
		old[r.ID] = r.Row
	}

	out, err := reg.Run(context.Background(), b.Refresh.Script, reg.Input{
		Board: reg.Board{ID: b.ID, Name: b.Name, Slug: b.Slug}, Columns: inCols, Rows: inRows, Now: now})
	var mr MergeResult
	if err == nil {
		in := Output{Complete: out.Complete}
		for _, o := range out.Rows {
			in.Rows = append(in.Rows, OutputRow{Key: o.Key, Cells: o.Cells})
		}
		mr, err = MergeRefresh(rows, in, cols)
	}
	if err != nil {
		st := Status{LastRunAt: ms, LastOkAt: prev.LastOkAt, OK: false, Detail: detail(err)}
		if err := putStatus(s, id, st); err != nil {
			return err
		}
		return postCard(fd, *b, false, st.Detail)
	}

	var changes []store.Change
	kept := map[string]bool{}
	for _, r := range mr.Rows {
		if r.ID == "" {
			r.ID = newID()
		}
		kept[r.ID] = true
		if was, ok := old[r.ID]; ok && reflect.DeepEqual(was.Cells, r.Cells) {
			continue
		}
		c, err := change("board_rows", r.ID, rowRec{Row: r, BoardID: id, Owner: b.Owner, Shared: b.Shared})
		if err != nil {
			return err
		}
		changes = append(changes, c)
	}
	for rid, r := range old {
		if !kept[rid] {
			// The delete keeps the row's data, as the web view's does, so it still names its board and owner.
			c, err := change("board_rows", rid, rowRec{Row: r, BoardID: id, Owner: b.Owner, Shared: b.Shared})
			if err != nil {
				return err
			}
			c.Deleted = true
			changes = append(changes, c)
		}
	}
	if len(changes) > 0 {
		if _, err := s.Add(changes); err != nil {
			return err
		}
	}
	st := Status{LastRunAt: ms, LastOkAt: ms, OK: true, Added: mr.Added, Updated: mr.Updated, Removed: mr.Removed}
	if err := putStatus(s, id, st); err != nil {
		return err
	}
	return postCard(fd, *b, true, "")
}

// postCard puts the board's Now card up on a failed run and clears it on a good one. One card per board.
func postCard(fd *feed.Feed, b boardRec, ok bool, why string) error {
	if fd == nil {
		return nil
	}
	c := RefreshItem(Board{ID: b.ID, Name: b.Name, Refresh: b.Refresh}, ok)
	if c == nil {
		return fd.Clear("board-refresh:" + b.ID)
	}
	return fd.Post(cards.Card{ID: c.ID, Kind: cards.KindMessage, Lane: cards.LaneNow, Title: c.Text, Body: why})
}

// startRun runs a board in the background, unless one is going already.
func startRun(s *store.Store, fd *feed.Feed, id string, now time.Time) bool {
	if !acquire(id) {
		return false
	}
	go func() {
		defer release(id)
		if err := runBoard(s, fd, id, now); err != nil {
			log.Printf("boards: refresh %s: %v", id, err)
		}
	}()
	return true
}

// Sweep is the daily job: every board RefreshDue says is due runs now, one after another.
func Sweep(s *store.Store, fd *feed.Feed, now time.Time) error {
	sn, err := read(s, sync.Viewer{Household: true})
	if err != nil {
		return err
	}
	var errs []error
	for _, b := range sn.boards {
		if b.Refresh == nil || !RefreshDue(Board{ID: b.ID, Name: b.Name, Refresh: b.Refresh}, sn.statusOf(b.ID), now.UnixMilli()) {
			continue
		}
		if !acquire(b.ID) {
			continue
		}
		errs = append(errs, runBoard(s, fd, b.ID, now))
		release(b.ID)
	}
	return errors.Join(errs...)
}

// clearStale turns a run that a restart cut short into a failed one, so the board is not stuck "running".
func clearStale(s *store.Store) error {
	sn, err := read(s, sync.Viewer{Household: true})
	if err != nil {
		return err
	}
	for _, b := range sn.boards {
		st := sn.statusOf(b.ID)
		if st == nil || !st.Running || isBusy(b.ID) {
			continue
		}
		st.Running, st.OK, st.Detail = false, false, "the hub restarted during the run"
		if err := putStatus(s, b.ID, *st); err != nil {
			return err
		}
	}
	return nil
}

// refreshRoutes registers the run calls and the custom page on mux, behind the device-key door like the rest.
func refreshRoutes(mux *http.ServeMux, s *store.Store, fd *feed.Feed, devices *auth.Devices, dir *people.Directory) {
	if err := clearStale(s); err != nil {
		log.Printf("boards: clear stale runs: %v", err)
	}
	viewer := func(r *http.Request) sync.Viewer { return viewerOf(devices, dir, r.Header.Get("Authorization")) }

	// POST /v1/boards/{id}/refresh: run now. 202 while it runs; 409 when a run is already going.
	mux.HandleFunc("POST /v1/boards/{id}/refresh", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		sn, err := read(s, viewer(r))
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		b := sn.boardByID(id)
		if b == nil {
			http.Error(w, "no such board", 404)
			return
		}
		if b.Refresh == nil {
			http.Error(w, "this board has no refresh script", 422)
			return
		}
		if !startRun(s, fd, id, time.Now()) {
			http.Error(w, "already running", 409)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]string{"state": "running"})
	})

	// GET /boards/{slug}/: the board's custom page (kind page), with the contract's Content-Security-Policy.
	mux.HandleFunc("GET /boards/{slug}/", func(w http.ResponseWriter, r *http.Request) {
		slug := r.PathValue("slug")
		sn, err := read(s, viewer(r))
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		visible := false
		for _, b := range sn.boards {
			if b.Slug == slug && b.Kind == "page" {
				visible = true
			}
		}
		page, ok := reg.Page(slug)
		if !visible || !ok || r.URL.Path != "/boards/"+slug+"/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", cspPage)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
}

// openRun starts a run when the board is due (rule 8), as the board is opened (GET /v1/boards/{id}).
func openRun(s *store.Store, fd *feed.Feed, b boardRec, st *Status, now time.Time) {
	if RefreshDue(Board{ID: b.ID, Name: b.Name, Refresh: b.Refresh}, st, now.UnixMilli()) {
		startRun(s, fd, b.ID, now)
	}
}
