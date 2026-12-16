package search

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// Routes mounts GET /v1/search. who says who asked; sync's guard wraps the mux as for every other route.
func Routes(mux *http.ServeMux, ix *Index, who func(*http.Request) Viewer) {
	mux.HandleFunc("GET /v1/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		v := who(r)
		v.Include = strings.Split(strings.Join(q["include"], ","), ",")
		v.Limit = 5
		if n, err := strconv.Atoi(q.Get("limit")); err == nil {
			v.Limit = min(max(n, 1), 50)
		}
		groups, err := ix.Query(q.Get("q"), v)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		type item struct {
			ID        string `json:"id"`
			Table     string `json:"table"`
			Title     string `json:"title"`
			Subtitle  string `json:"subtitle"`
			Snippet   string `json:"snippet"`
			At        int64  `json:"at"`
			Open      string `json:"open"`
			Untrusted bool   `json:"untrusted"`
		}
		type group struct {
			Group string `json:"group"`
			Total int    `json:"total"`
			Items []item `json:"items"`
		}
		out := []group{}
		for _, g := range groups {
			if want := q.Get("group"); want != "" && want != g.Group {
				continue
			}
			gr := group{Group: g.Group, Total: g.Total, Items: []item{}}
			for _, h := range g.Hits {
				d := h.Doc
				gr.Items = append(gr.Items, item{ID: d.ID, Table: d.Table, Title: d.Title, Subtitle: d.Subtitle,
					Snippet: h.Snippet, At: d.UpdatedAt, Open: d.Open, Untrusted: d.Untrusted})
			}
			out = append(out, gr)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"q": q.Get("q"), "groups": out})
	})
}
