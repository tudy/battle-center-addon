package things

import (
	"strings"

	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/search"
	"github.com/tudy/tuditek-hub/core/store"
)

// SearchSource is the group "things" of contract/search. It reads the live store, also on the port with a copy in memory.
// Never the price, shop or note.
func (m *Module) SearchSource() search.Source {
	return search.Source{Group: "things", Tables: []string{tblThings, tblPlaces}, Store: m.s,
		Load: func(*store.Store, *feed.Feed) ([]search.Doc, error) {
			st, err := m.load()
			if err != nil {
				return nil, err
			}
			out := []search.Doc{}
			for _, t := range st.things {
				if t.Removed != nil {
					continue
				}
				d := search.Doc{ID: t.ID, Group: "things", Table: tblThings, Title: t.Name, Subtitle: PlaceWords(t.PlaceID, st.places),
					Open: "/things/" + t.ID, UpdatedAt: st.at[tblThings+"/"+t.ID], Owner: t.Owner, Fields: map[string]string{}}
				for k, v := range map[string]string{"place": d.Subtitle, "tags": strings.Join(t.Tags, ", "), "maker": t.Maker, "model": t.Model, "serial": t.Serial} {
					if v != "" {
						d.Fields[k] = v
					}
				}
				out = append(out, d)
			}
			return out, nil
		}}
}
