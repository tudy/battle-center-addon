// Package imported holds the four trackers moved in from the old artifacts (BD6, inventory in docs/boards/INVENTORY.md).
// Each is a kind "page" board whose page is boards/imported/{slug}/page.html, the published page as it was.
// Seed adds their board rows once; a row the owner deleted is not added again.
package imported

import (
	"encoding/json"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
)

// Page is one moved page: its slug (the URL and the file folder), the board name and its refresh state (none: no script).
type Page struct {
	Slug string
	Name string
}

// Pages lists the moved pages in the order of the inventory.
var Pages = []Page{
	{Slug: "package-order-tracker", Name: "Package order tracker"},
	{Slug: "wishlist-page", Name: "Wishlist"},
	{Slug: "claude-tools", Name: "Claude tools by category"},
	{Slug: "stock-room-picks", Name: "Stock Room picks"},
}

// Seed writes the board row of every moved page that has no row yet, in one change batch. It returns how many it wrote.
// shortcut: the rows are written with fixed ids and the household owner; per-person ownership comes with the data rebuild.
func Seed(s *store.Store, now time.Time) (int, error) {
	have, err := s.Latest("boards")
	if err != nil {
		return 0, err
	}
	seen := map[string]bool{}
	for _, c := range have {
		seen[c.ID] = true
	}
	var cs []store.Change
	for _, p := range Pages {
		id := "imported-" + p.Slug
		if seen[id] {
			continue
		}
		data, err := json.Marshal(map[string]any{
			"id": id, "name": p.Name, "slug": p.Slug, "kind": "page", "template": nil, "view": "table",
			"groupBy": nil, "sortBy": nil, "refresh": nil, "page": "boards/imported/" + p.Slug + "/page.html",
			"owner": "household", "shared": true,
		})
		if err != nil {
			return 0, err
		}
		cs = append(cs, store.Change{Table: "boards", ID: id, UpdatedAt: now.UnixMilli(), DeviceID: "hub", Data: data})
	}
	if len(cs) == 0 {
		return 0, nil
	}
	if _, err := s.Add(cs); err != nil {
		return 0, err
	}
	return len(cs), nil
}
