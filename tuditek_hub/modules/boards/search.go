package boards

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/search"
	"github.com/tudy/tuditek-hub/core/store"
)

// SearchSource is the board rows in the one search box (contract/search). The title is the row's first text column;
// every text, link and choice cell is searched, and the board's name too. The subtitle is the board's name and the
// next two cells. A row takes its board's owner and shared flag.
func SearchSource() search.Source {
	return search.Source{Group: "boards", Tables: []string{"boards", "board_columns", "board_rows"}, Load: loadSearch}
}

type stamped[T any] struct {
	v  T
	at int64
}

// latestOf is the live rows of tbl with their change times, deleted ones left out.
func latestOf[T any](s *store.Store, tbl string) ([]stamped[T], error) {
	cs, err := s.Latest(tbl)
	if err != nil {
		return nil, err
	}
	out := []stamped[T]{}
	for _, c := range cs {
		if c.Deleted {
			continue
		}
		var v T
		if json.Unmarshal(c.Data, &v) != nil {
			store.Skip(c) // one bad row never takes the rest down
			continue
		}
		out = append(out, stamped[T]{v, c.UpdatedAt})
	}
	return out, nil
}

func loadSearch(s *store.Store, _ *feed.Feed) ([]search.Doc, error) {
	bs, err := latestOf[boardRec](s, "boards")
	if err != nil {
		return nil, err
	}
	cs, err := latestOf[colRec](s, "board_columns")
	if err != nil {
		return nil, err
	}
	rs, err := latestOf[rowRec](s, "board_rows")
	if err != nil {
		return nil, err
	}
	boards := map[string]boardRec{}
	for _, b := range bs {
		boards[b.v.ID] = b.v
	}
	cols := map[string][]colRec{}
	for _, c := range cs {
		cols[c.v.BoardID] = append(cols[c.v.BoardID], c.v)
	}
	for _, list := range cols {
		sort.SliceStable(list, func(i, j int) bool { return list[i].Order < list[j].Order })
	}
	out := []search.Doc{}
	// One doc per board, so a board with no rows is still found by its name (bc-08).
	for _, b := range bs {
		out = append(out, search.Doc{ID: b.v.ID, Group: "boards", Table: "boards", Title: b.v.Name, UpdatedAt: b.at,
			Owner: b.v.Owner, Shared: b.v.Shared, Open: "/boards/" + b.v.ID, Fields: map[string]string{}})
	}
	for _, r := range rs {
		b, ok := boards[r.v.BoardID]
		if !ok {
			continue
		}
		d := search.Doc{ID: r.v.ID, Group: "boards", Table: "board_rows", UpdatedAt: r.at, Owner: b.Owner, Shared: b.Shared,
			Untrusted: r.v.Untrusted, Open: fmt.Sprintf("/boards/%s#%s", b.ID, r.v.ID), Fields: map[string]string{"board": b.Name}}
		titleCol := ""
		parts := []string{b.Name}
		for _, c := range cols[b.ID] {
			v, _ := r.v.Cells[c.ID].(string)
			if titleCol == "" && c.Type == "text" {
				titleCol = c.ID
				d.Title = v
			} else if c.Type == "text" || c.Type == "link" || c.Type == "choice" {
				if v != "" {
					d.Fields[c.ID] = v
				}
			}
			if c.ID != titleCol && v != "" && len(parts) < 3 {
				parts = append(parts, v)
			}
		}
		d.Subtitle = strings.Join(parts, " · ")
		out = append(out, d)
	}
	return out, nil
}
