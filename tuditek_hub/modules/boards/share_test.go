package boards

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/sync"
)

func colIDOf(t *testing.T, sn snap, boardID, name string) string {
	t.Helper()
	for _, c := range sn.columnsOf(boardID) {
		if strings.EqualFold(c.Name, name) {
			return c.ID
		}
	}
	t.Fatalf("no column %s", name)
	return ""
}

func TestShareLandsAsOneUntrustedRow(t *testing.T) {
	mux, s := newHub(t)
	_, out := call(t, mux, "POST", "/v1/boards", `{"name":"Wishlist","template":"wishlist"}`)
	b := out["board"].(map[string]any)
	boardID, slug := b["id"].(string), b["slug"].(string)

	// "not money" does not fit the Price column, so that cell is left empty and the row still lands.
	rowID, err := ShareRowAdder(s)("household", slug, map[string]any{"name": "Kettle", "price": "not money", "shop": "Shop X"})
	if err != nil {
		t.Fatal(err)
	}
	sn, err := read(s, sync.Viewer{Household: true})
	if err != nil {
		t.Fatal(err)
	}
	rows := sn.rowsOf(boardID)
	if len(rows) != 1 || rows[0].ID != rowID || rows[0].Source != "share" || !rows[0].Untrusted {
		t.Fatalf("rows = %+v, want one untrusted share row %s", rows, rowID)
	}
	if rows[0].Cells[colIDOf(t, sn, boardID, "Name")] != "Kettle" {
		t.Fatalf("name cell = %v", rows[0].Cells)
	}
	if _, ok := rows[0].Cells[colIDOf(t, sn, boardID, "Price")]; ok {
		t.Fatalf("bad price should be left empty, got %v", rows[0].Cells)
	}

	// The row is served by GET /v1/boards/{id}.
	_, got := call(t, mux, "GET", "/v1/boards/"+boardID, "")
	raw, _ := json.Marshal(got)
	if !strings.Contains(string(raw), rowID) || !strings.Contains(string(raw), `"untrusted":true`) {
		t.Fatalf("GET board does not show the row: %s", raw)
	}
}

func TestShareNeverCreatesABoard(t *testing.T) {
	mux, s := newHub(t)
	call(t, mux, "POST", "/v1/boards", `{"name":"Wishlist","template":"wishlist"}`)
	_, err := ShareRowAdder(s)("household", "packages", map[string]any{"name": "Kettle"})
	if err == nil || err.Error() != "make the Wishlist (or Packages) board first" {
		t.Fatalf("err = %v, want the make-the-board message", err)
	}
	sn, _ := read(s, sync.Viewer{Household: true})
	if len(sn.boards) != 1 {
		t.Fatalf("boards = %d, want 1 (no board created)", len(sn.boards))
	}
}
