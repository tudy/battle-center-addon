// Package boards is the boards module (stage 2b): the hub's calls for boards and their paste.
// Rules: rules.go (the one definition). Contract: contract/boards/README.md. Routes sit on the same mux as sync,
// so the device-key door in core/sync guards them.
package boards

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	reg "github.com/tudy/tuditek-hub/boards"
	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
)

const householdOwner = "household" // the owner of rows with no person (same as core/sync)

var columnTypes = []string{"text", "number", "money", "date", "link", "choice", "check"}

// Board, column and row records as the change log stores them (camelCase, README "Data").
type sortRec struct {
	Column string `json:"column"`
	Dir    string `json:"dir"`
}

type boardRec struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Slug     string   `json:"slug"`
	Kind     string   `json:"kind"`
	Template *string  `json:"template"`
	View     string   `json:"view"`
	GroupBy  *string  `json:"groupBy"`
	SortBy   *sortRec `json:"sortBy"`
	Refresh  *Refresh `json:"refresh"`
	Page     *string  `json:"page"`
	Owner    string   `json:"owner"`
	Shared   bool     `json:"shared"`
}

type colRec struct {
	Column
	BoardID string `json:"boardId"`
	Order   int    `json:"order"`
	Owner   string `json:"owner"`
	Shared  bool   `json:"shared"`
}

type rowRec struct {
	Row
	BoardID string `json:"boardId"`
	Owner   string `json:"owner"`
	Shared  bool   `json:"shared"`
}

type statusRec struct {
	ID string `json:"id"`
	Status
}

// snap is the live data one caller may see.
type snap struct {
	boards   []boardRec
	cols     []colRec
	rows     []rowRec
	statuses map[string]Status
	changed  map[string]int64 // board id → its newest change, epoch ms: the board, its columns and rows, deletes too
}

// touch notes the change c for its board: a boards row by its own id, any other row by the boardId it carries.
func (sn snap) touch(c store.Change) {
	id := c.ID
	if c.Table != "boards" {
		var d struct {
			BoardID string `json:"boardId"`
		}
		_ = json.Unmarshal(c.Data, &d) // a delete with no data names no board, so it counts for none
		id = d.BoardID
	}
	sn.changed[id] = max(sn.changed[id], c.UpdatedAt)
}

// updatedAt is when board b last changed: a page board by its page file's date, any other by its newest change.
// A page built into the hub has no file date, so it falls back to the newest change.
func (sn snap) updatedAt(b boardRec) int64 {
	if b.Kind == "page" {
		if t, ok := reg.PageDate(b.Slug); ok {
			return t.UnixMilli()
		}
	}
	return sn.changed[b.ID]
}

// live returns the newest, non-deleted rows of tbl that v may see, and hands each change v may see to touch.
func live[T any](s *store.Store, tbl string, v sync.Viewer, touch func(store.Change)) ([]T, error) {
	cs, err := s.Latest(tbl)
	if err != nil {
		return nil, err
	}
	out := []T{}
	for _, c := range sync.VisibleChanges(v, cs) {
		touch(c)
		if c.Deleted {
			continue
		}
		var t T
		if json.Unmarshal(c.Data, &t) != nil {
			store.Skip(c) // one bad row never takes the rest down
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func read(s *store.Store, v sync.Viewer) (snap, error) {
	sn := snap{changed: map[string]int64{}}
	var err error
	if sn.boards, err = live[boardRec](s, "boards", v, sn.touch); err != nil {
		return sn, err
	}
	if sn.cols, err = live[colRec](s, "board_columns", v, sn.touch); err != nil {
		return sn, err
	}
	if sn.rows, err = live[rowRec](s, "board_rows", v, sn.touch); err != nil {
		return sn, err
	}
	// Status has no owner: it is shown for the boards this viewer sees, nothing else.
	sn.statuses = map[string]Status{}
	visible := map[string]bool{}
	for _, b := range sn.boards {
		visible[b.ID] = true
	}
	st, err := live[statusRec](s, "board_status", sync.Viewer{Household: true}, func(store.Change) {})
	if err != nil {
		return sn, err
	}
	for _, x := range st {
		if visible[x.ID] {
			sn.statuses[x.ID] = x.Status
		}
	}
	return sn, nil
}

func (sn snap) columnsOf(boardID string) []colRec {
	out := []colRec{}
	for _, c := range sn.cols {
		if c.BoardID == boardID {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}

func (sn snap) rowsOf(boardID string) []rowRec {
	out := []rowRec{}
	for _, r := range sn.rows {
		if r.BoardID == boardID {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}

// state is rule 9 for one board, at now.
func (sn snap) state(b boardRec, now int64) string {
	var st *Status
	if x, ok := sn.statuses[b.ID]; ok {
		st = &x
	}
	return RefreshState(Board{ID: b.ID, Name: b.Name, Refresh: b.Refresh}, st, now)
}

// viewerOf is who asks: the person behind a live device key, else the household (as core/sync).
func viewerOf(devices *auth.Devices, dir *people.Directory, header string) sync.Viewer {
	key, _ := strings.CutPrefix(header, "Bearer ")
	if devices != nil && dir != nil {
		if id, ok := devices.Who(key); ok {
			if p, ok := dir.ByDevice(id); ok { // a key with no person is the owner's own device (SC1)
				return sync.Viewer{Person: p.ID, Sole: dir.Sole()}
			}
		}
	}
	return sync.Viewer{Household: true}
}

// ownerOf is what a row written by v gets as its owner.
func ownerOf(v sync.Viewer) string {
	if v.Household || v.Person == "" {
		return householdOwner
	}
	return v.Person
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// change wraps one record as a change the hub writes.
func change(tbl, id string, v any) (store.Change, error) {
	data, err := json.Marshal(v)
	return store.Change{Table: tbl, ID: id, UpdatedAt: time.Now().UnixMilli(), DeviceID: "hub", Data: data}, err
}

// errLimit is a 413: a request past a limit named in the contract.
type errLimit string

func (e errLimit) Error() string { return string(e) }

func checkName(name string) error {
	n := utf8.RuneCountInString(strings.TrimSpace(name))
	if n < 1 || n > 60 {
		return fmt.Errorf("name must be 1 to 60 characters")
	}
	return nil
}

// checkColumn is the column's field rules: name, type, choices and currency.
func checkColumn(c Column) error {
	if n := utf8.RuneCountInString(c.Name); n < 1 || n > 40 {
		return fmt.Errorf("column name must be 1 to 40 characters")
	}
	if !contains(columnTypes, c.Type) {
		return fmt.Errorf("column %q: unknown type %q", c.Name, c.Type)
	}
	if c.Type == "choice" {
		if len(c.Choices) < 1 || len(c.Choices) > 20 {
			return fmt.Errorf("column %q: a choice column needs 1 to 20 choices", c.Name)
		}
	} else if len(c.Choices) > 0 {
		return fmt.Errorf("column %q: only a choice column has choices", c.Name)
	}
	return nil
}

// ValidateCells checks a row's cells against its columns (rule 4). The hub uses it to refuse a change with 422.
func ValidateCells(cols []Column, cells map[string]any) error {
	for _, c := range cols {
		v, ok := cells[c.ID]
		if !ok {
			continue
		}
		if _, err := ParseCell(c.Type, v, c); err != nil {
			return fmt.Errorf("column %q: %w", c.Name, err)
		}
	}
	return nil
}

// Routes registers the boards calls on mux. The viewer of each request decides what it sees.
func Routes(mux *http.ServeMux, s *store.Store, devices *auth.Devices, dir *people.Directory, fd *feed.Feed) {
	viewer := func(r *http.Request) sync.Viewer { return viewerOf(devices, dir, r.Header.Get("Authorization")) }
	reply := func(w http.ResponseWriter, v any, err error) {
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	decode := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(v); err != nil {
			http.Error(w, err.Error(), 400)
			return false
		}
		return true
	}
	fail := func(w http.ResponseWriter, err error) {
		switch e := err.(type) {
		case errLimit:
			http.Error(w, string(e), 413)
		default:
			http.Error(w, err.Error(), 422)
		}
	}

	refreshRoutes(mux, s, fd, devices, dir)

	mux.HandleFunc("GET /v1/boards", func(w http.ResponseWriter, r *http.Request) {
		sn, err := read(s, viewer(r))
		if err != nil {
			reply(w, nil, err)
			return
		}
		sort.SliceStable(sn.boards, func(i, j int) bool { return sn.boards[i].Name < sn.boards[j].Name })
		out := []map[string]any{}
		now := time.Now().UnixMilli()
		for _, b := range sn.boards {
			out = append(out, map[string]any{"board": b, "columns": sn.columnsOf(b.ID),
				"rowCount": len(sn.rowsOf(b.ID)), "state": sn.state(b, now), "updatedAt": sn.updatedAt(b)})
		}
		reply(w, out, nil)
	})

	mux.HandleFunc("GET /v1/boards/{id}", func(w http.ResponseWriter, r *http.Request) {
		sn, err := read(s, viewer(r))
		if err != nil {
			reply(w, nil, err)
			return
		}
		id := r.PathValue("id")
		for _, b := range sn.boards {
			if b.ID != id {
				continue
			}
			openRun(s, fd, b, sn.statusOf(id), time.Now())
			var status any
			if st, ok := sn.statuses[id]; ok {
				status = st
			}
			reply(w, map[string]any{"board": b, "columns": sn.columnsOf(id), "rows": sn.rowsOf(id),
				"status": status, "state": sn.state(b, time.Now().UnixMilli())}, nil)
			return
		}
		http.Error(w, "no such board", 404)
	})

	// POST /v1/boards {name, template}: a new board with the template's columns and view.
	mux.HandleFunc("POST /v1/boards", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name     string `json:"name"`
			Template string `json:"template"`
		}
		if !decode(w, r, &in) {
			return
		}
		if in.Template == "" {
			in.Template = "blank"
		}
		var tpl *Template
		for i := range Templates {
			if Templates[i].ID == in.Template {
				tpl = &Templates[i]
			}
		}
		if tpl == nil {
			fail(w, fmt.Errorf("unknown template %q", in.Template))
			return
		}
		if err := checkName(in.Name); err != nil {
			fail(w, err)
			return
		}
		v := viewer(r)
		sn, err := read(s, sync.Viewer{Household: true}) // slugs are unique across every board
		if err != nil {
			reply(w, nil, err)
			return
		}
		taken := []string{}
		for _, b := range sn.boards {
			taken = append(taken, b.Slug)
		}
		owner := ownerOf(v)
		name := strings.TrimSpace(in.Name)
		b := boardRec{ID: newID(), Name: name, Slug: SlugOf(name, taken), Kind: "data", Template: &in.Template,
			View: tpl.View, Owner: owner}
		cols, err := newColumns(tpl.Columns, b.ID, owner, false)
		if err != nil {
			fail(w, err)
			return
		}
		if tpl.GroupBy != nil {
			for _, c := range cols {
				if c.Name == *tpl.GroupBy {
					b.GroupBy = &c.ID
				}
			}
		}
		cs, err := boardChanges([]boardRec{b}, cols, nil)
		if err == nil {
			_, err = s.Add(cs)
		}
		reply(w, map[string]any{"board": b, "columns": cols}, err)
	})

	// POST /v1/boards/paste {text}: what a paste would become. Saves nothing.
	mux.HandleFunc("POST /v1/boards/paste", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text string `json:"text"`
		}
		if !decode(w, r, &in) {
			return
		}
		p := SplitPaste(in.Text)
		if err := limits(p.Cells, len(p.Names)); err != nil {
			fail(w, err)
			return
		}
		cols := []Column{}
		for i, name := range p.Names {
			vals := []string{}
			for _, row := range p.Cells {
				vals = append(vals, row[i])
			}
			g := GuessType(vals)
			col := Column{Name: name, Type: g.Type, Choices: g.Choices}
			if col.Type == "money" {
				col.Currency = "CAD"
			}
			cols = append(cols, col)
		}
		problems := []map[string]any{}
		for ri, row := range p.Cells {
			for ci, raw := range row {
				if strings.TrimSpace(raw) == "" {
					continue
				}
				if _, err := ParseCell(cols[ci].Type, raw, cols[ci]); err != nil {
					problems = append(problems, map[string]any{"row": ri, "column": cols[ci].Name, "text": raw})
				}
			}
		}
		reply(w, map[string]any{"format": p.Format, "header": p.Header, "columns": cols, "rows": p.Cells,
			"problems": problems}, nil)
	})

	// POST /v1/boards/from-paste {name, columns, rows}: saves the board. A cell that does not fit is left empty.
	mux.HandleFunc("POST /v1/boards/from-paste", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name    string   `json:"name"`
			Columns []Column `json:"columns"`
			Rows    [][]any  `json:"rows"`
		}
		if !decode(w, r, &in) {
			return
		}
		if err := checkName(in.Name); err != nil {
			fail(w, err)
			return
		}
		if len(in.Columns) < 1 {
			fail(w, fmt.Errorf("a board needs at least one column"))
			return
		}
		raw := make([][]string, len(in.Rows))
		for i, row := range in.Rows {
			for _, c := range row {
				raw[i] = append(raw[i], rawString(c))
			}
		}
		if err := limits(raw, len(in.Columns)); err != nil {
			fail(w, err)
			return
		}
		v := viewer(r)
		owner := ownerOf(v)
		for i := range in.Columns {
			if in.Columns[i].Type == "money" && in.Columns[i].Currency == "" {
				in.Columns[i].Currency = "CAD"
			}
			if err := checkColumn(in.Columns[i]); err != nil {
				fail(w, err)
				return
			}
		}
		sn, err := read(s, sync.Viewer{Household: true})
		if err != nil {
			reply(w, nil, err)
			return
		}
		taken := []string{}
		for _, b := range sn.boards {
			taken = append(taken, b.Slug)
		}
		name := strings.TrimSpace(in.Name)
		b := boardRec{ID: newID(), Name: name, Slug: SlugOf(name, taken), Kind: "data", View: "table", Owner: owner}
		cols, err := newColumns(in.Columns, b.ID, owner, false)
		if err != nil {
			fail(w, err)
			return
		}
		rowsOut := []rowRec{}
		added, skipped := 0, 0
		for i, cells := range raw {
			vals := map[string]any{}
			empty := true
			for ci, text := range cells {
				if ci >= len(cols) || strings.TrimSpace(text) == "" {
					continue
				}
				empty = false
				val, err := ParseCell(cols[ci].Type, text, cols[ci].Column)
				if err != nil {
					skipped++
					continue
				}
				if val != nil {
					vals[cols[ci].ID] = val
				}
			}
			if empty {
				continue
			}
			added++
			rowsOut = append(rowsOut, rowRec{Row: Row{ID: newID(), Order: float64(i), Source: "paste", Cells: vals},
				BoardID: b.ID, Owner: owner})
		}
		cs, err := boardChanges([]boardRec{b}, cols, rowsOut)
		if err == nil {
			_, err = s.Add(cs)
		}
		reply(w, map[string]any{"board": b, "columns": cols, "added": added, "skipped": skipped}, err)
	})
}

// newColumns gives each column an id, its board and its order.
func newColumns(in []Column, boardID, owner string, shared bool) ([]colRec, error) {
	out := []colRec{}
	for i, c := range in {
		if c.Type == "money" && c.Currency == "" {
			c.Currency = "CAD"
		}
		if err := checkColumn(c); err != nil {
			return nil, err
		}
		c.ID = newID()
		out = append(out, colRec{Column: c, BoardID: boardID, Order: i, Owner: owner, Shared: shared})
	}
	return out, nil
}

// limits is the 413 check of the contract: rows, columns and text cell size.
func limits(cells [][]string, ncols int) error {
	if len(cells) > MaxRows {
		return errLimit(fmt.Sprintf("a board holds at most %d rows", MaxRows))
	}
	if ncols > MaxColumns {
		return errLimit(fmt.Sprintf("a board holds at most %d columns", MaxColumns))
	}
	for _, row := range cells {
		for _, c := range row {
			if utf8.RuneCountInString(c) > MaxTextChars {
				return errLimit(fmt.Sprintf("a cell holds at most %d characters", MaxTextChars))
			}
		}
	}
	return nil
}

// boardChanges is the change batch that saves a board, its columns and its rows.
func boardChanges(bs []boardRec, cols []colRec, rows []rowRec) ([]store.Change, error) {
	out := []store.Change{}
	add := func(tbl, id string, v any) error {
		c, err := change(tbl, id, v)
		out = append(out, c)
		return err
	}
	for _, b := range bs {
		if err := add("boards", b.ID, b); err != nil {
			return nil, err
		}
	}
	for _, c := range cols {
		if err := add("board_columns", c.ID, c); err != nil {
			return nil, err
		}
	}
	for _, r := range rows {
		if err := add("board_rows", r.ID, r); err != nil {
			return nil, err
		}
	}
	return out, nil
}
