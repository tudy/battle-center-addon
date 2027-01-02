// Package search is the one search box. Rules and cases: contract/search/README.md and cases.json. The index lives in
// memory only and is never written to disk.
package search

import (
	"sort"
	"strings"
	"unicode"

	"github.com/tudy/tuditek-hub/core/people"
)

// Groups is the fixed order of the answer (rule 6).
var Groups = []string{"tasks", "things", "routines", "boards", "notes", "shares", "inbox", "log"}

const (
	maxQuery   = 200 // characters of the query that are read
	maxTokens  = 8
	defLimit   = 5
	snipLength = 120
)

// Doc is one searchable item. Title is searched first; Fields are the other text searched.
type Doc struct {
	ID        string            `json:"id"`
	Group     string            `json:"group"`
	Table     string            `json:"table,omitempty"`
	Title     string            `json:"title"`
	Fields    map[string]string `json:"fields"`
	Subtitle  string            `json:"subtitle,omitempty"`
	Open      string            `json:"open,omitempty"`
	UpdatedAt int64             `json:"updatedAt"`
	Owner     string            `json:"owner"`
	Shared    bool              `json:"shared"`
	Untrusted bool              `json:"untrusted,omitempty"`
	Deleted   bool              `json:"deleted,omitempty"`
}

// Viewer says who searches and on what screen (rules 3 and 4). All is the household token, which sees every item as sync does.
type Viewer struct {
	Viewer   string   `json:"viewer"`
	All      bool     `json:"all,omitempty"`
	House    bool     `json:"house,omitempty"`
	Unlocked bool     `json:"unlocked,omitempty"`
	Sole     bool     `json:"sole,omitempty"` // the home's only person: rows with no person are theirs too
	Include  []string `json:"include,omitempty"`
	Limit    int      `json:"limit,omitempty"`
}

// Hit is one item of an answer, with the field that matched as its snippet.
type Hit struct {
	Doc     Doc
	Snippet string
}

// Group is one group of an answer: its total matches and the first Limit of them.
type Group struct {
	Group string
	Total int
	Hits  []Hit
}

// entry is a Doc with its text already normalized and split into tokens.
type entry struct {
	d      Doc
	norm   string
	title  []string
	others []string
}

// Rank answers q over items for v: the groups in order, empty ones left out.
func Rank(items []Doc, q string, v Viewer) []Group {
	return rank(prepareAll(items), q, v)
}

func prepareAll(items []Doc) []entry {
	out := make([]entry, len(items))
	for i, d := range items {
		out[i] = prepare(d)
	}
	return out
}

func prepare(d Doc) entry {
	e := entry{d: d, norm: normalize(d.Title), title: words(d.Title)}
	for _, v := range d.Fields {
		e.others = append(e.others, words(v)...)
	}
	return e
}

func rank(es []entry, q string, v Viewer) []Group {
	qt := tokens(q)
	if len(qt) == 0 {
		return nil
	}
	nq := normalize(q)
	limit := v.Limit
	if limit <= 0 {
		limit = defLimit
	}
	var out []Group
	for _, g := range Groups {
		// Messages are only ever their owner's: the household token and a House device have no person, so they get none.
		if g == "inbox" && (v.House || v.Viewer == "" || !contains(v.Include, "inbox")) {
			continue
		}
		if g == "things" && v.House { // refused to a House device, even unlocked (contract/things rule 1)
			continue
		}
		type scored struct {
			e *entry
			s int
		}
		var hits []scored
		for i := range es {
			e := &es[i]
			if e.d.Group != g || !visible(e.d, v) {
				continue
			}
			if s := score(e, qt, nq); s > 0 {
				hits = append(hits, scored{e, s})
			}
		}
		if len(hits) == 0 {
			continue
		}
		sort.SliceStable(hits, func(i, j int) bool {
			a, b := hits[i], hits[j]
			if a.s != b.s {
				return a.s > b.s
			}
			if a.e.d.UpdatedAt != b.e.d.UpdatedAt {
				return a.e.d.UpdatedAt > b.e.d.UpdatedAt
			}
			return a.e.d.ID < b.e.d.ID
		})
		grp := Group{Group: g, Total: len(hits)}
		for _, h := range hits[:min(limit, len(hits))] {
			grp.Hits = append(grp.Hits, Hit{Doc: h.e.d, Snippet: snippet(h.e.d, qt)})
		}
		out = append(out, grp)
	}
	return out
}

// score is rule 5: every token must start a word of the title (+3) or of another field (+1); a title that starts with the query adds 1.
func score(e *entry, qt []string, nq string) int {
	s := 0
	for _, t := range qt {
		switch {
		case anyPrefix(e.title, t):
			s += 3
		case anyPrefix(e.others, t):
			s++
		default:
			return 0
		}
	}
	if strings.HasPrefix(e.norm, nq) {
		s++
	}
	return s
}

// visible is rule 3: people.Visible, plus the household token that sees every item.
func visible(d Doc, v Viewer) bool {
	if d.Deleted {
		return false
	}
	if v.Sole && people.Unowned(d.Owner) {
		d.Owner = v.Viewer
	}
	return v.All || people.Visible(v.Viewer, v.House, v.Unlocked, people.Item{Owner: d.Owner, Shared: d.Shared})
}

// snippet is the first field, in key order, with a word that matches; cut to 120 characters around that word. Empty
// when only the title matched.
func snippet(d Doc, qt []string) string {
	keys := make([]string, 0, len(d.Fields))
	for k := range d.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := d.Fields[k]; anyMatch(words(v), qt) {
			return around(v, qt)
		}
	}
	return ""
}

// around cuts v to snipLength characters, moved along only when the first match would fall outside the start.
func around(v string, qt []string) string {
	r := []rune(v)
	if len(r) <= snipLength {
		return v
	}
	from := 0
	for i := 0; i < len(r); i++ {
		if !inWord(r[i]) {
			continue
		}
		end := i
		for end < len(r) && inWord(r[end]) {
			end++
		}
		if anyMatch(words(string(r[i:end])), qt) {
			if end > snipLength {
				from = min(max(i-snipLength/3, 0), len(r)-snipLength)
			}
			break
		}
		i = end
	}
	return string(r[from : from+snipLength])
}

// Normalize is rule 1 for the modules that compare names as the search does (contract/things rule 6).
func Normalize(s string) string { return normalize(s) }

// normalize is rule 1: accents folded, lower case, white space collapsed and trimmed.
func normalize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if f, ok := folds[r]; ok {
			r = f
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// folds maps accented Latin letters to their plain letter. shortcut: covers Latin-1 letters only, upgrade: full NFKD when a text package is approved in docs/SCOPE.md.
var folds = map[rune]rune{}

func init() {
	pair := func(from, to string) {
		a, b := []rune(from), []rune(to)
		if len(a) != len(b) {
			panic("search: fold table lengths differ")
		}
		for i := range a {
			folds[a[i]] = b[i]
		}
	}
	pair("àáâãäåèéêëìíîïòóôõöùúûüýÿñç", "aaaaaaeeeeiiiiooooouuuuyync")
	pair("ÀÁÂÃÄÅÈÉÊËÌÍÎÏÒÓÔÕÖÙÚÛÜÝÑÇ", "AAAAAAEEEEIIIIOOOOOUUUUYNC")
}

// Asks says whether q has anything to search for (rule 2); Cut is what of it is read.
func Asks(q string) bool { return len(tokens(q)) > 0 }

func Cut(q string) string {
	if r := []rune(q); len(r) > maxQuery {
		return string(r[:maxQuery])
	}
	return q
}

// tokens is rule 2: the first 200 characters, normalized, split on anything that is not a letter or digit, at most 8.
func tokens(q string) []string {
	parts := words(Cut(q))
	if len(parts) > maxTokens {
		parts = parts[:maxTokens]
	}
	return parts
}

// words is every word of an item's text: rule 2's limits are for what is typed, never for what is searched.
func words(s string) []string {
	return strings.FieldsFunc(normalize(s), func(r rune) bool { return !inWord(r) })
}

func inWord(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Mn, r)
}

func anyPrefix(words []string, t string) bool {
	for _, w := range words {
		if strings.HasPrefix(w, t) {
			return true
		}
	}
	return false
}

func anyMatch(words, qt []string) bool {
	for _, t := range qt {
		if anyPrefix(words, t) {
			return true
		}
	}
	return false
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
