package things

// The rules of contract/things, numbered as there, each a pure function that cases.json proves (rules_test.go).
// Rules 14 and 15, the reminders, are remind.go's (OW4).

import (
	"cmp"
	"encoding/json"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/search"
)

// Thing is one thing somebody owns (contract: things).
type Thing struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	PlaceID  *string  `json:"placeId"`
	Warranty *string  `json:"warranty"`
	BoughtOn *string  `json:"boughtOn"`
	Price    *int64   `json:"price"`
	Shop     string   `json:"shop"`
	Maker    string   `json:"maker"`
	Model    string   `json:"model"`
	Serial   string   `json:"serial"`
	Tags     []string `json:"tags"`
	Note     string   `json:"note"`
	Jobs     []Job    `json:"jobs"`
	Lent     *Lent    `json:"lent"`
	Files    []File   `json:"files"`
	Owner    string   `json:"owner"`
	AddedAt  int64    `json:"addedAt"`
	V        int64    `json:"v"`
	Removed  *int64   `json:"removed"`
}

// Job is something to do to a thing. Day is the day of the month it was given (rule 11).
type Job struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Next  *string `json:"next"`
	Every int     `json:"every"`
	Day   int     `json:"day"`
	Done  []Turn  `json:"done"`
}

// Turn is one time a job was done.
type Turn struct {
	Due string `json:"due"`
	On  string `json:"on"`
}

// Lent says who has a thing.
type Lent struct {
	To    string  `json:"to"`
	Since string  `json:"since"`
	AskOn *string `json:"askOn"`
}

// File is a photo or paper of a thing; its bytes are kept under SHA256.
type File struct {
	SHA256  string `json:"sha256"`
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Mime    string `json:"mime"`
	Size    int64  `json:"size"`
	At      int64  `json:"at"`
	Removed bool   `json:"removed"`
}

// Place is where things stand (contract: thing_places).
type Place struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	ParentID *string `json:"parentId"`
	Removed  bool    `json:"removed"`
	V        int64   `json:"v"`
}

// rooms are always there, in Home Assistant's order, with contract/home's ids. They never change, so they are not rows.
var rooms = []Place{{ID: "living", Name: "Living Room", V: 1}, {ID: "kitchen", Name: "Kitchen", V: 1},
	{ID: "bed", Name: "Bedroom", V: 1}, {ID: "bath", Name: "Bathroom", V: 1}, {ID: "office", Name: "Office", V: 1}}

func roomNo(id string) int { return slices.IndexFunc(rooms, func(p Place) bool { return p.ID == id }) }

// Caller is who sent a request.
type Caller struct {
	Key    string `json:"key"`    // setup | ha | device | readonly
	Person string `json:"person"` // the person the device is linked to, or ""
	People int    `json:"people"` // how many people the home has
}

// MayOpen is rule 1: a device of nobody is the house's as soon as the home has a person.
func MayOpen(c Caller) bool {
	return c.Key == "setup" || c.Key == "ha" || c.Key == "device" && (c.Person != "" || c.People == 0)
}

// sees is the rest of rule 1: whose things.
func sees(c Caller, t Thing) bool {
	return c.Person == "" || t.Owner == c.Person || c.People == 1 && people.Unowned(t.Owner)
}

// space is white space as the contract's other copies know it (JavaScript's \s).
func space(r rune) bool { return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r) }

// Clean is rule 2: text as it is stored.
func Clean(s string, lines bool) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	s = strings.Map(func(r rune) rune {
		if r < ' ' && r != '\t' && r != '\n' || r == 0x7f || r == 0x200e || r == 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, s)
	if lines {
		return strings.TrimFunc(s, space)
	}
	return strings.Join(strings.FieldsFunc(s, space), " ")
}

// field is one that a device sends, and whether a JSON value is allowed in it.
type field struct {
	name string
	ok   func(any) bool
}

var (
	idRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	kinds = []string{"photo", "receipt", "manual", "paper"}

	addFields = []field{
		{"name", text(1, 80, false)},
		{"placeId", orNull(isID)},
		{"warranty", orNull(func(v any) bool { return v == "lifetime" || isDay(v) })},
		{"boughtOn", orNull(isDay)},
		{"price", orNull(whole(0, 100_000_000))},
		{"shop", text(0, 80, false)}, {"maker", text(0, 80, false)}, {"model", text(0, 80, false)}, {"serial", text(0, 80, false)},
		{"tags", list(20, text(1, 30, false), func(v any) any { return search.Normalize(Clean(v.(string), false)) })},
		{"note", text(0, 2000, true)},
		{"jobs", list(20, func(v any) bool {
			j := object(v, "id", "name", "next", "every")
			return len(j) == 4 && isID(j["id"]) && text(1, 60, false)(j["name"]) && orNull(isDay)(j["next"]) && whole(0, 120)(j["every"])
		}, func(v any) any { return v.(map[string]any)["id"] })},
		{"lent", orNull(func(v any) bool {
			l := object(v, "to", "since", "askOn")
			return len(l) == 3 && text(1, 60, false)(l["to"]) && isDay(l["since"]) &&
				(l["askOn"] == nil || isDay(l["askOn"]) && l["askOn"].(string) >= l["since"].(string))
		})},
	}
	changeFields = append(slices.Clone(addFields),
		field{"files", list(40, func(v any) bool {
			f := object(v, "sha256", "kind", "name", "removed")
			_, sha := f["sha256"].(string)
			return sha && maybe(f, "kind", func(v any) bool { k, _ := v.(string); return slices.Contains(kinds, k) }) &&
				maybe(f, "name", text(1, 120, false)) && maybe(f, "removed", isBool)
		}, func(v any) any { return v.(map[string]any)["sha256"] })},
		field{"removed", isBool})
)

func isID(v any) bool   { s, ok := v.(string); return ok && idRe.MatchString(s) }
func isBool(v any) bool { _, ok := v.(bool); return ok }
func isDay(v any) bool {
	s, _ := v.(string)
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

func orNull(ok func(any) bool) func(any) bool { return func(v any) bool { return v == nil || ok(v) } }

func text(lo, hi int, lines bool) func(any) bool {
	return func(v any) bool {
		s, ok := v.(string)
		n := utf8.RuneCountInString(Clean(s, lines))
		return ok && n >= lo && n <= hi
	}
}

func whole(lo, hi float64) func(any) bool {
	return func(v any) bool { n, ok := v.(float64); return ok && n == math.Trunc(n) && n >= lo && n <= hi }
}

// list allows at most hi values, each ok and each with a key of its own.
func list(hi int, ok func(any) bool, key func(any) any) func(any) bool {
	return func(v any) bool {
		vs, is := v.([]any)
		if !is || len(vs) > hi {
			return false
		}
		seen := map[any]bool{}
		for _, x := range vs {
			if !ok(x) || seen[key(x)] {
				return false
			}
			seen[key(x)] = true
		}
		return true
	}
}

// object returns v when it is an object with no other keys than these, else nil.
func object(v any, keys ...string) map[string]any {
	m, _ := v.(map[string]any)
	for k := range m {
		if !slices.Contains(keys, k) {
			return nil
		}
	}
	return m
}

func maybe(m map[string]any, k string, ok func(any) bool) bool {
	v, there := m[k]
	return !there || ok(v)
}

// Valid is rule 3: the first wrong field of an "add" or a "change", or "".
func Valid(call string, body map[string]any) string {
	fields := changeFields
	if call == "add" {
		fields = addFields
	}
	unknown := map[string]bool{}
	for k := range body {
		unknown[k] = true
	}
	for _, f := range fields {
		delete(unknown, f.name)
		if v, there := body[f.name]; there && !f.ok(v) || !there && call == "add" && f.name == "name" {
			return f.name
		}
	}
	first := ""
	for k := range unknown {
		if first == "" || k < first {
			first = k
		}
	}
	return first
}

const (
	maxFile = 20 << 20 // bytes
	maxSide = 4096     // pixels: a small file can open into a picture that fills the memory
)

// Sent is a file as it arrived; the sides are a picture's.
type Sent struct {
	Kind, Mime    string
	Size          int64
	Width, Height int
}

// Takes is rule 4: "" when this file may be kept, else the error.
func Takes(f Sent) string {
	picture := f.Mime == "image/jpeg" || f.Mime == "image/png"
	switch {
	case f.Size > maxFile:
		return "too-big"
	case !slices.Contains(kinds, f.Kind) || !picture && (f.Mime != "application/pdf" || f.Kind == "photo"):
		return "kind"
	case picture && max(f.Width, f.Height) > maxSide:
		return "too-big"
	}
	return ""
}

// way is a place and those above it, outermost first; empty when it isn't known. A ring of places ends.
func way(id *string, places []Place) []Place {
	var out []Place
	for id != nil {
		i := slices.IndexFunc(places, func(p Place) bool { return p.ID == *id })
		if i < 0 || slices.ContainsFunc(out, func(p Place) bool { return p.ID == *id }) {
			break
		}
		out = append(out, places[i])
		id = places[i].ParentID
	}
	slices.Reverse(out)
	return out
}

func words(ps []Place) string {
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}

// PlaceWords is rule 5: "Office, Desk, Drawer 2".
func PlaceWords(id *string, places []Place) string { return words(way(id, places)) }

// PlaceOrder is rule 6: the live places, each followed by what is inside it.
func PlaceOrder(places []Place) []string {
	inside := map[string][]Place{}
	for _, p := range places {
		if !p.Removed {
			parent := ""
			if p.ParentID != nil {
				parent = *p.ParentID
			}
			inside[parent] = append(inside[parent], p)
		}
	}
	rank := func(p Place) int {
		if n := roomNo(p.ID); n >= 0 {
			return n
		}
		return len(rooms)
	}
	out := []string{}
	var walk func(parent string)
	walk = func(parent string) {
		ps := inside[parent]
		slices.SortFunc(ps, func(a, b Place) int {
			return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(search.Normalize(a.Name), search.Normalize(b.Name)), cmp.Compare(a.ID, b.ID))
		})
		for _, p := range ps {
			out = append(out, p.ID)
			walk(p.ID)
		}
	}
	walk("")
	return out
}

// ByName is rule 6's order of things.
func ByName(things []Thing) []Thing {
	return slices.SortedFunc(slices.Values(things), func(a, b Thing) int {
		return cmp.Or(cmp.Compare(search.Normalize(a.Name), search.Normalize(b.Name)), cmp.Compare(a.ID, b.ID))
	})
}

// Heading is one place on a room's page and the things in it.
type Heading struct {
	Words string   `json:"words"`
	IDs   []string `json:"ids"`
}

// RoomPage is rule 6: a room's live things under their places.
func RoomPage(room string, things []Thing, places []Place) []Heading {
	out := []Heading{}
	for _, id := range PlaceOrder(places) {
		w := way(&id, places)
		if w[0].ID != room {
			continue
		}
		h := Heading{Words: words(w[1:])}
		for _, t := range ByName(things) {
			if t.Removed == nil && t.PlaceID != nil && *t.PlaceID == id {
				h.IDs = append(h.IDs, t.ID)
			}
		}
		if len(h.IDs) > 0 {
			out = append(out, h)
		}
	}
	return out
}

// Tag is a tag and how many live things have it.
type Tag struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// Tags is rule 7.
func Tags(things []Thing) []Tag {
	at, out := map[string]int{}, []Tag{}
	for _, t := range slices.SortedFunc(slices.Values(things), func(a, b Thing) int {
		return cmp.Or(cmp.Compare(a.AddedAt, b.AddedAt), cmp.Compare(a.ID, b.ID))
	}) {
		if t.Removed != nil {
			continue
		}
		for _, g := range t.Tags {
			k := search.Normalize(g)
			i, ok := at[k]
			if !ok {
				i = len(out)
				at[k], out = i, append(out, Tag{Name: g})
			}
			out[i].Count++
		}
	}
	slices.SortFunc(out, func(a, b Tag) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(search.Normalize(a.Name), search.Normalize(b.Name)))
	})
	return out
}

func day(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }

// addMonths is the day n months on; a short month takes its last day.
func addMonths(d string, n, dayOfMonth int) time.Time {
	t := day(d)
	last := time.Date(t.Year(), t.Month()+time.Month(n)+1, 0, 0, 0, 0, 0, time.UTC)
	return last.AddDate(0, 0, min(dayOfMonth, last.Day())-last.Day())
}

// DaysLeft is rule 8; nil for none and lifetime.
func DaysLeft(warranty *string, today string) *int {
	if warranty == nil || !isDay(*warranty) {
		return nil
	}
	n := int(day(*warranty).Sub(day(today)) / (24 * time.Hour))
	return &n
}

// Due is one date of a thing: a warranty's end, a job's day or the day to ask for it back.
type Due struct {
	Kind    string `json:"kind"`
	ThingID string `json:"thingId"`
	JobID   string `json:"jobId,omitempty"`
	Date    string `json:"date"`
}

// dated is every date of the live things, in the order of rule 9.
func dated(things []Thing) []Due {
	out := []Due{}
	for _, t := range things {
		if t.Removed != nil {
			continue
		}
		if t.Warranty != nil && isDay(*t.Warranty) {
			out = append(out, Due{Kind: "warranty", ThingID: t.ID, Date: *t.Warranty})
		}
		for _, j := range t.Jobs {
			if j.Next != nil {
				out = append(out, Due{Kind: "job", ThingID: t.ID, JobID: j.ID, Date: *j.Next})
			}
		}
		if t.Lent != nil && t.Lent.AskOn != nil {
			out = append(out, Due{Kind: "lent", ThingID: t.ID, Date: *t.Lent.AskOn})
		}
	}
	rank := map[string]int{"warranty": 0, "job": 1, "lent": 2}
	slices.SortFunc(out, func(a, b Due) int {
		return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(rank[a.Kind], rank[b.Kind]), cmp.Compare(a.ThingID, b.ThingID), cmp.Compare(a.JobID, b.JobID))
	})
	return out
}

// Needs is rule 9: what needs somebody today.
func Needs(things []Thing, today string) []Due {
	return slices.DeleteFunc(dated(things), func(e Due) bool {
		if e.Kind == "warranty" {
			left := *DaysLeft(&e.Date, today)
			return left < 0 || left > 30
		}
		return e.Date > today
	})
}

// DateGroup is one group of the Dates tab.
type DateGroup struct {
	Group string `json:"group"`
	Items []Due  `json:"items"`
}

// Dates is rule 10.
func Dates(things []Thing, today string) []DateGroup {
	month, next := today[:7], addMonths(today, 1, 1).Format("2006-01")
	in := map[string][]Due{}
	for _, e := range dated(things) {
		g := "later"
		switch {
		case e.Date < today && e.Kind == "warranty":
			g = "over"
		case e.Date < today:
			g = "late"
		case e.Date[:7] == month || e.Date[:7] == next:
			g = e.Date[:7]
		}
		in[g] = append(in[g], e)
	}
	slices.Reverse(in["over"])
	out := []DateGroup{}
	for _, g := range []string{"late", month, next, "later", "over"} {
		if len(in[g]) > 0 {
			out = append(out, DateGroup{g, in[g]})
		}
	}
	return out
}

// NextDate is rule 11: the day a job comes back after on, or nil when it is over.
func NextDate(j Job, on string) *string {
	if j.Every == 0 || j.Next == nil {
		return nil
	}
	for n := j.Every; ; n += j.Every {
		d := addMonths(*j.Next, n, j.Day)
		if d.Year() > 9999 { // a day has four digits for its year
			return nil
		}
		if d.After(day(on)) {
			s := d.Format(time.DateOnly)
			return &s
		}
	}
}

// done is rule 11's Done and Undo: the job after the tap, unchanged when there is nothing to do; false: it changed elsewhere.
func done(j Job, due, on string, undo bool) (Job, bool) {
	isNext, n := j.Next != nil && *j.Next == due, len(j.Done)
	switch {
	case undo && n > 0 && j.Done[n-1].Due == due:
		j.Next, j.Done = &due, j.Done[:n-1]
		return j, true
	case undo:
		return j, isNext
	case isNext:
		j.Next = NextDate(j, on)
		j.Done = append(slices.Clone(j.Done), Turn{due, on})
		j.Done = j.Done[max(0, n+1-24):]
		return j, true
	}
	return j, slices.ContainsFunc(j.Done, func(t Turn) bool { return t.Due == due })
}

// as turns a JSON value that Valid let through into its type.
func as[T any](v any) T {
	var out T
	b, _ := json.Marshal(v)
	_ = json.Unmarshal(b, &out)
	return out
}

// Apply is rule 12: the thing after a change that Valid let through; false when it names a file the thing can't have so.
func Apply(t Thing, set map[string]any, now int64) (Thing, bool) {
	for k, v := range set {
		switch k {
		case "name":
			t.Name = Clean(v.(string), false)
		case "placeId":
			t.PlaceID = as[*string](v)
		case "warranty":
			t.Warranty = as[*string](v)
		case "boughtOn":
			t.BoughtOn = as[*string](v)
		case "price":
			t.Price = as[*int64](v)
		case "shop":
			t.Shop = Clean(v.(string), false)
		case "maker":
			t.Maker = Clean(v.(string), false)
		case "model":
			t.Model = Clean(v.(string), false)
		case "serial":
			t.Serial = Clean(v.(string), false)
		case "note":
			t.Note = Clean(v.(string), true)
		case "tags":
			t.Tags = as[[]string](v)
			for i, g := range t.Tags {
				t.Tags[i] = Clean(g, false)
			}
		case "lent":
			if t.Lent = as[*Lent](v); t.Lent != nil {
				t.Lent.To = Clean(t.Lent.To, false)
			}
		case "jobs":
			was := t.Jobs
			t.Jobs = as[[]Job](v)
			for i := range t.Jobs {
				t.Jobs[i] = keepTurns(t.Jobs[i], was)
			}
		case "files":
			files := slices.Clone(t.Files)
			for _, x := range v.([]any) {
				f := x.(map[string]any)
				i := slices.IndexFunc(files, func(h File) bool { return h.SHA256 == f["sha256"] })
				if i < 0 {
					return t, false
				}
				if kind, ok := f["kind"].(string); ok {
					if kind == "photo" && files[i].Mime == "application/pdf" { // rule 4: a PDF is no photo
						return t, false
					}
					files[i].Kind = kind
				}
				if name, ok := f["name"].(string); ok {
					files[i].Name = Clean(name, false)
				}
				if removed, ok := f["removed"].(bool); ok {
					files[i].Removed = removed
				}
			}
			t.Files = files
		case "removed":
			if v == false {
				t.Removed = nil
			} else if t.Removed == nil {
				t.Removed = &now
			}
		}
	}
	return t, true
}

// keepTurns gives a job that was sent what the hub knows of it: its turns, and its day while its date isn't changed.
func keepTurns(j Job, was []Job) Job {
	j.Name, j.Day, j.Done = Clean(j.Name, false), 0, []Turn{}
	if j.Next != nil {
		j.Day = day(*j.Next).Day()
	}
	if i := slices.IndexFunc(was, func(w Job) bool { return w.ID == j.ID }); i >= 0 {
		j.Done = was[i].Done
		if reflect.DeepEqual(was[i].Next, j.Next) {
			j.Day = was[i].Day
		}
	}
	return j
}

// keep puts a file on a thing: once, with the kind sent, and a photo as the last one, so it is the one shown.
// held: the thing had it already. false: there is no room for another.
func keep(t Thing, f File) (next Thing, held, ok bool) {
	i := slices.IndexFunc(t.Files, func(x File) bool { return x.SHA256 == f.SHA256 })
	if i < 0 {
		if len(t.Files) >= 40 {
			return t, false, false
		}
		t.Files = append(slices.Clone(t.Files), f)
		return t, false, true
	}
	old := t.Files[i]
	shown := !slices.ContainsFunc(t.Files[i+1:], func(x File) bool { return x.Kind == "photo" && !x.Removed })
	if !old.Removed && old.Kind == f.Kind && (f.Kind != "photo" || shown) {
		return t, true, true
	}
	old.Kind, old.Removed = f.Kind, false
	t.Files = append(slices.Delete(slices.Clone(t.Files), i, i+1), old)
	return t, true, true
}

// Clash is rule 13: the fields of set that changed elsewhere, and not to the same.
func Clash(seen Thing, set map[string]any, now Thing) []string {
	part := func(t Thing, k string) any {
		switch k {
		case "removed":
			return t.Removed != nil
		case "jobs":
			out := [][]any{}
			for _, j := range t.Jobs {
				out = append(out, []any{j.ID, j.Name, as[string](j.Next), j.Every})
			}
			return out
		case "files":
			have := as[[]map[string]any](t.Files)
			out := []any{}
			for _, f := range as[[]map[string]any](set["files"]) {
				i := slices.IndexFunc(have, func(x map[string]any) bool { return x["sha256"] == f["sha256"] })
				for _, n := range []string{"kind", "name", "removed"} {
					if _, sent := f[n]; sent && i >= 0 {
						out = append(out, have[i][n])
					} else if sent {
						out = append(out, nil)
					}
				}
			}
			return out
		}
		return as[map[string]any](t)[k]
	}
	out := []string{}
	for _, f := range changeFields {
		v, sent := set[f.name]
		if !sent {
			continue
		}
		mine, _ := Apply(seen, map[string]any{f.name: v}, 1)
		n := part(now, f.name)
		if !reflect.DeepEqual(n, part(seen, f.name)) && !reflect.DeepEqual(n, part(mine, f.name)) {
			out = append(out, f.name)
		}
	}
	return out
}

// NextV is rule 13: the version the next change to a thing goes with.
func NextV(sent, answered int64) int64 { return min(answered, sent+1) }
