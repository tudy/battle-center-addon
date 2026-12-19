package search

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

// CoreSources are the lines core/search holds. Board rows come from modules/boards (SearchSource), registered in
// cmd/hub: boards imports this package, so it cannot be listed here.
func CoreSources() []Source {
	return []Source{
		table("tasks", "tasks", "title", nil, "due", "/tasks/{id}", false),
		routines(),
		notes(),
		shares(),
		table("inbox", "inbox_messages", "conversationName", []string{"sender", "text"}, "text", "/inbox/{app}/{conversationId}", true),
		logCards(),
	}
}

// table is one line of the contract's table: group, table, title field, other fields searched, subtitle field and
// the open page ({id} and any other text field of the row are filled in).
func table(group, tbl, title string, fields []string, sub, open string, untrusted bool) Source {
	return Source{Group: group, Tables: []string{tbl}, Load: func(s *store.Store, _ *feed.Feed) ([]Doc, error) {
		rs, err := rowsOf(s, tbl)
		if err != nil {
			return nil, err
		}
		out := make([]Doc, 0, len(rs))
		for _, r := range rs {
			d := Doc{ID: r.id, Group: group, Table: tbl, Title: str(r.m, title), Subtitle: str(r.m, sub),
				Open: fill(open, r.id, r.m), UpdatedAt: r.at, Owner: str(r.m, "owner"), Shared: flag(r.m, "shared"),
				Untrusted: untrusted || flag(r.m, "untrusted"), Fields: map[string]string{}}
			for _, f := range fields {
				if v := str(r.m, f); v != "" {
					d.Fields[f] = v
				}
			}
			out = append(out, d)
		}
		return out, nil
	}}
}

// notes searches the title, text and link of a note; the subtitle is the first line of its text.
func notes() Source {
	src := table("notes", "notes", "title", []string{"text", "link"}, "text", "/notes/{id}", false)
	load := src.Load
	src.Load = func(s *store.Store, fd *feed.Feed) ([]Doc, error) {
		docs, err := load(s, fd)
		for i := range docs {
			docs[i].Subtitle, _, _ = strings.Cut(docs[i].Subtitle, "\n")
		}
		return docs, err
	}
	return src
}

// shares searches waiting shares only: a filed share is found as what it became, a dismissed one is gone. The title
// is the suggested title, else the file name (a photo usually has no other text), else "Shared item". Always untrusted.
func shares() Source {
	return Source{Group: "shares", Tables: []string{"shares"}, Load: func(s *store.Store, _ *feed.Feed) ([]Doc, error) {
		rs, err := rowsOf(s, "shares")
		if err != nil {
			return nil, err
		}
		out := []Doc{}
		for _, r := range rs {
			if str(r.m, "status") != "waiting" {
				continue
			}
			sug, _ := r.m["suggestion"].(map[string]any)
			fields, _ := sug["fields"].(map[string]any)
			title := strings.TrimSpace(str(fields, "title"))
			if title == "" {
				title = str(r.m, "fileName")
			}
			if title == "" {
				title = "Shared item"
			}
			d := Doc{ID: r.id, Group: "shares", Table: "shares", Title: title, Subtitle: str(r.m, "fileName"),
				Open: "/share/" + r.id, UpdatedAt: r.at, Owner: str(r.m, "owner"), Shared: flag(r.m, "shared"),
				Untrusted: true, Fields: map[string]string{}}
			for _, f := range []string{"text", "subject", "url", "fileName"} {
				if v := str(r.m, f); v != "" {
					d.Fields[f] = v
				}
			}
			out = append(out, d)
		}
		return out, nil
	}}
}

// routines searches the routine's name, its step names and says how many steps and minutes it has.
func routines() Source {
	return Source{Group: "routines", Tables: []string{"routines", "steps"}, Load: func(s *store.Store, _ *feed.Feed) ([]Doc, error) {
		rs, err := rowsOf(s, "routines")
		if err != nil {
			return nil, err
		}
		ss, err := rowsOf(s, "steps")
		if err != nil {
			return nil, err
		}
		sort.SliceStable(ss, func(i, j int) bool { return num(ss[i].m, "order") < num(ss[j].m, "order") })
		names := map[string][]string{}
		secs := map[string]float64{}
		for _, st := range ss {
			rid := str(st.m, "routineId")
			names[rid] = append(names[rid], str(st.m, "name"))
			secs[rid] += num(st.m, "seconds")
		}
		out := make([]Doc, 0, len(rs))
		for _, r := range rs {
			out = append(out, Doc{ID: r.id, Group: "routines", Table: "routines", Title: str(r.m, "name"),
				Fields:   map[string]string{"steps": strings.Join(names[r.id], " ")},
				Subtitle: fmt.Sprintf("%d steps · %d min", len(names[r.id]), int(secs[r.id])/60),
				Open:     "/routines/" + r.id, UpdatedAt: r.at, Owner: str(r.m, "owner"), Shared: flag(r.m, "shared")})
		}
		return out, nil
	}}
}

// logCards searches the Log lane: the feed cards the hub shows there. Cards carry no owner, so everyone sees them.
func logCards() Source {
	return Source{Group: "log", Tables: []string{"feed", "feed_done"}, Load: func(_ *store.Store, fd *feed.Feed) ([]Doc, error) {
		snap, err := fd.Snapshot()
		if err != nil {
			return nil, err
		}
		out := make([]Doc, 0, len(snap.Log))
		for _, c := range snap.Log {
			d := Doc{ID: c.ID, Group: "log", Table: "feed", Title: c.Title, Subtitle: time.UnixMilli(c.UpdatedAt).Format("Mon 2 Jan 15:04"),
				Open: "/log#" + c.ID, UpdatedAt: c.UpdatedAt, Shared: true, Untrusted: c.Untrusted}
			if c.Body != "" {
				d.Fields = map[string]string{"body": c.Body}
			}
			out = append(out, d)
		}
		return out, nil
	}}
}

// row is one live row of a table with its change time.
type row struct {
	id string
	at int64
	m  map[string]any
}

func rowsOf(s *store.Store, tbl string) ([]row, error) {
	cs, err := s.Latest(tbl)
	if err != nil {
		return nil, err
	}
	out := []row{}
	for _, c := range cs {
		if c.Deleted {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(c.Data, &m); err != nil {
			return nil, fmt.Errorf("%s %s: %w", tbl, c.ID, err)
		}
		out = append(out, row{id: c.ID, at: c.UpdatedAt, m: m})
	}
	return out, nil
}

func str(m map[string]any, k string) string {
	if k == "" {
		return ""
	}
	s, _ := m[k].(string)
	return s
}

func num(m map[string]any, k string) float64 {
	f, _ := m[k].(float64)
	return f
}

func flag(m map[string]any, k string) bool {
	b, _ := m[k].(bool)
	return b
}

func fill(tpl, id string, m map[string]any) string {
	out := strings.ReplaceAll(tpl, "{id}", id)
	for k := range m {
		out = strings.ReplaceAll(out, "{"+k+"}", str(m, k))
	}
	return out
}
