package boards

import (
	"fmt"
	"strings"

	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
	"github.com/tudy/tuditek-hub/modules/share"
)

// ShareRowAdder files a share into the owner's Wishlist or Packages board as one untrusted row (SH1 calls it).
// It never creates a board. The row goes through the same checks as /v1/changes: the batch rules, then the row's own.
func ShareRowAdder(s *store.Store) share.RowAdder {
	return func(owner, slug string, fields map[string]any) (string, error) {
		sn, err := read(s, sync.Viewer{Household: true})
		if err != nil {
			return "", err
		}
		var b *boardRec
		for i := range sn.boards {
			if (sn.boards[i].Owner == owner || people.Unowned(sn.boards[i].Owner)) && sn.boards[i].Slug == slug {
				b = &sn.boards[i]
				break
			}
		}
		if b == nil {
			return "", fmt.Errorf("make the Wishlist (or Packages) board first")
		}
		in := map[string]string{}
		for k, v := range fields {
			in[strings.ToLower(strings.TrimSpace(k))] = rawString(v)
		}
		cells := map[string]any{}
		for _, c := range sn.columnsOf(b.ID) {
			raw := strings.TrimSpace(in[strings.ToLower(c.Name)])
			if raw == "" {
				continue
			}
			if val, err := ParseCell(c.Type, raw, c.Column); err == nil && val != nil { // rule 4: a cell that does not fit stays empty
				cells[c.ID] = val
			}
		}
		order := 0.0
		for _, r := range sn.rowsOf(b.ID) {
			if r.Order >= order {
				order = r.Order + 1
			}
		}
		id := newID()
		c, err := change("board_rows", id, rowRec{Row: Row{ID: id, Order: order, Source: "share", Untrusted: true,
			Cells: cells}, BoardID: b.ID, Owner: b.Owner, Shared: b.Shared})
		if err != nil {
			return "", err
		}
		batch, err := batchRule(s, []store.Change{c})
		if err != nil {
			return "", err
		}
		for _, x := range batch {
			if x.Table == "board_rows" && !x.Deleted {
				if err := checkRow(x.Data); err != nil {
					return "", err
				}
			}
		}
		if _, err := s.Add(batch); err != nil {
			return "", err
		}
		return id, nil
	}
}
