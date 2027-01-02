// Package things keeps what somebody owns: things, where they are, their photos and papers, and who has them.
// Contract: contract/things/README.md. Its tables are in the live store on both ports and are written here only.
// A price or a serial number never goes into a log: only ids and errors do.
package things

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"math"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

const (
	tblThings = "things"
	tblPlaces = "thing_places"
	hubDevice = "hub"
	maxJSON   = 64 << 10
	maxDeep   = 5
)

// Module holds the things. One Module serves both ports, so a change on one waits for a change on the other.
type Module struct {
	s     *store.Store
	files string // the folder shares keep their files in too
	small string // the small pictures made so far
	now   func() int64

	mu     sync.Mutex // one change at a time
	shrink sync.Mutex // one picture opened at a time: a large one takes much memory

	zone  func() *time.Location // the home's: set by Remind
	feeds []*feed.Feed          // where reminders go: set by Feeds
}

// New makes the module over the live store. files is the folder the hub keeps uploads in.
func New(live *store.Store, files string) *Module {
	return &Module{s: live, files: files, small: filepath.Join(filepath.Dir(files), "small"),
		now: func() int64 { return time.Now().UnixMilli() }}
}

// Who returns the caller of a request.
type Who func(r *http.Request) Caller

// Routes mounts the calls of contract/things on mux.
func Routes(mux *http.ServeMux, m *Module, who Who) {
	// open answers a call for those who may open Things, and always with JSON.
	open := func(pattern string, serve func(w http.ResponseWriter, r *http.Request, c Caller) (answer, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			c := who(r)
			a, err := fail(http.StatusForbidden, "house"), error(nil)
			if MayOpen(c) {
				a, err = serve(w, r, c)
			}
			if err != nil {
				log.Printf("things: %s: %v", pattern, err)
				a = fail(http.StatusInternalServerError, "failed")
			}
			a.send(w)
		})
	}
	// change answers a call with a JSON body, on the newest state, one at a time.
	change := func(pattern string, do func(r *http.Request, c Caller, st *state, body map[string]any) answer) {
		open(pattern, func(w http.ResponseWriter, r *http.Request, c Caller) (answer, error) {
			body, bad := readJSON(w, r)
			if bad != nil {
				return *bad, nil
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			st, err := m.load()
			if err != nil {
				return answer{}, err
			}
			a := do(r, c, st, body)
			return a, m.write(st)
		})
	}
	open("GET /v1/things", m.list)
	change("PUT /v1/things/{id}", m.add)
	change("PATCH /v1/things/{id}", m.patch)
	change("POST /v1/things/{id}/jobs/{job}/done", m.jobDone)
	change("PUT /v1/things/places/{id}", m.place)
	open("POST /v1/things/{id}/files", m.postFile)
	open("GET /v1/things/{id}/files/{sha256}", m.getFile)
}

// answer is what a call says. Status 0: it was sent already (a file, or "not modified").
type answer struct {
	status int
	body   map[string]any
}

func fail(status int, code string) answer { return answer{status, map[string]any{"error": code}} }

func wrongField(name string) answer {
	return answer{http.StatusUnprocessableEntity, map[string]any{"error": "field", "field": name}}
}

var notFound = fail(http.StatusNotFound, "not-found")

func thingIs(status int, t Thing) answer { return answer{status, map[string]any{"thing": t}} }

func (a answer) send(w http.ResponseWriter) {
	if a.status == 0 {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(a.status)
	_ = json.NewEncoder(w).Encode(a.body)
}

// readJSON reads a body that must be one JSON object. What is wrong with it is never repeated.
func readJSON(w http.ResponseWriter, r *http.Request) (map[string]any, *answer) {
	var body map[string]any
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxJSON))
	a := fail(http.StatusBadRequest, "bad-json")
	var big *http.MaxBytesError
	if errors.As(err, &big) {
		a = fail(http.StatusRequestEntityTooLarge, "too-big")
	}
	if err != nil || json.Unmarshal(b, &body) != nil || body == nil {
		return nil, &a
	}
	return body, nil
}

// state is every thing and place as stored, and what a call changes of them.
type state struct {
	things []Thing
	places []Place          // the rooms first
	at     map[string]int64 // table/id -> when its newest row was written
	dirty  map[string]any   // table/id -> the row to write
}

func (m *Module) load() (*state, error) {
	st := &state{places: slices.Clone(rooms), at: map[string]int64{}, dirty: map[string]any{}}
	read := func(tbl string, row func(data []byte) error) error {
		cs, err := m.s.Latest(tbl)
		if err != nil {
			return err
		}
		for _, c := range cs {
			if row(c.Data) != nil {
				store.Skip(c) // one bad row never takes the rest down
			}
			st.at[tbl+"/"+c.ID] = c.UpdatedAt
		}
		return nil
	}
	err := read(tblThings, func(b []byte) error {
		var t Thing
		err := json.Unmarshal(b, &t)
		if err == nil {
			st.things = append(st.things, t)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	err = read(tblPlaces, func(b []byte) error {
		var p Place
		err := json.Unmarshal(b, &p)
		if err == nil {
			st.places = append(st.places, p)
		}
		return err
	})
	slices.SortFunc(st.things, func(a, b Thing) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(st.places[len(rooms):], func(a, b Place) int { return strings.Compare(a.ID, b.ID) })
	return st, err
}

// write stores everything a call changed in one go, each row newer than the one before it.
func (m *Module) write(st *state) error {
	var cs []store.Change
	for _, k := range slices.Sorted(maps.Keys(st.dirty)) {
		b, err := json.Marshal(st.dirty[k])
		if err != nil {
			return err
		}
		tbl, id, _ := strings.Cut(k, "/")
		cs = append(cs, store.Change{Table: tbl, ID: id, UpdatedAt: max(m.now(), st.at[k]+1), DeviceID: hubDevice, Data: b})
	}
	if len(cs) == 0 {
		return nil
	}
	if _, err := m.s.Add(cs); err != nil {
		return err
	}
	if err := m.refresh(); err != nil { // the change is stored: a card that lags is not the call's failure
		log.Printf("things: remind: %v", err)
	}
	return nil
}

// find returns the thing with this id, if this caller may see it.
func (st *state) find(c Caller, id string) (Thing, bool) {
	i := slices.IndexFunc(st.things, func(t Thing) bool { return t.ID == id })
	if i < 0 || !sees(c, st.things[i]) {
		return Thing{}, false
	}
	return st.things[i], true
}

func (st *state) known(place *string) bool { return place == nil || len(way(place, st.places)) > 0 }

// put keeps a changed thing under its next version.
func (st *state) put(t Thing) Thing {
	t.V++
	if t.Removed == nil {
		st.revive(t.PlaceID)
	}
	st.dirty[tblThings+"/"+t.ID] = t
	return t
}

// revive brings a removed place back, and those above it: nothing live stands in a removed place.
func (st *state) revive(place *string) {
	for _, p := range way(place, st.places) {
		if p.Removed {
			p.Removed = false
			p.V++
			st.dirty[tblPlaces+"/"+p.ID] = p
		}
	}
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// version reads a {v}: a whole number.
func version(v any) (int64, bool) {
	n, ok := v.(float64)
	return int64(n), ok && n == math.Trunc(n)
}

func (m *Module) list(w http.ResponseWriter, r *http.Request, c Caller) (answer, error) {
	st, err := m.load()
	if err != nil {
		return answer{}, err
	}
	things := slices.DeleteFunc(st.things, func(t Thing) bool { return !sees(c, t) })
	if things == nil {
		things = []Thing{}
	}
	body := map[string]any{"things": things, "places": st.places, "tags": Tags(things)}
	b, err := json.Marshal(body)
	if err != nil {
		return answer{}, err
	}
	sum := sha256.Sum256(b) // the same answer has the same version, whatever else was written
	v := hex.EncodeToString(sum[:12])
	w.Header().Set("ETag", `"`+v+`"`)
	if strings.Contains(r.Header.Get("If-None-Match"), `"`+v+`"`) {
		w.WriteHeader(http.StatusNotModified)
		return answer{}, nil
	}
	body["version"] = v
	return answer{http.StatusOK, body}, nil
}

func (m *Module) add(r *http.Request, c Caller, st *state, body map[string]any) answer {
	id := r.PathValue("id")
	if slices.ContainsFunc(st.things, func(t Thing) bool { return t.ID == id }) {
		if t, ok := st.find(c, id); ok {
			return thingIs(http.StatusOK, t)
		}
		return notFound
	}
	if !isID(id) {
		return wrongField("id")
	}
	if f := Valid("add", body); f != "" {
		return wrongField(f)
	}
	t, _ := Apply(Thing{ID: id, Tags: []string{}, Jobs: []Job{}, Files: []File{}, Owner: c.Person, AddedAt: m.now()}, body, m.now())
	if t.Owner == "" {
		t.Owner = "household"
	}
	if !st.known(t.PlaceID) {
		return wrongField("placeId")
	}
	return thingIs(http.StatusCreated, st.put(t))
}

func (m *Module) patch(r *http.Request, c Caller, st *state, body map[string]any) answer {
	t, ok := st.find(c, r.PathValue("id"))
	if !ok {
		return notFound
	}
	v, ok := version(body["v"])
	if !ok {
		return wrongField("v")
	}
	set, ok := body["set"].(map[string]any)
	if !ok {
		return wrongField("set")
	}
	if f := Valid("change", set); f != "" {
		return wrongField(f)
	}
	next, ok := Apply(t, set, m.now())
	switch {
	case !ok:
		return wrongField("files")
	case !st.known(next.PlaceID):
		return wrongField("placeId")
	case same(t, next):
		return thingIs(http.StatusOK, t)
	case v != t.V:
		return changed("thing", t)
	}
	return thingIs(http.StatusOK, st.put(next))
}

// changed is the 409: it changed elsewhere, and this is the newer one.
func changed(what string, now any) answer {
	return answer{http.StatusConflict, map[string]any{"error": "changed", what: now}}
}

func (m *Module) jobDone(r *http.Request, c Caller, st *state, body map[string]any) answer {
	t, ok := st.find(c, r.PathValue("id"))
	i := slices.IndexFunc(t.Jobs, func(j Job) bool { return j.ID == r.PathValue("job") })
	if !ok || i < 0 {
		return notFound
	}
	for _, f := range []string{"due", "on"} {
		if !isDay(body[f]) {
			return wrongField(f)
		}
	}
	if !maybe(body, "undo", isBool) {
		return wrongField("undo")
	}
	j, ok := done(t.Jobs[i], body["due"].(string), body["on"].(string), body["undo"] == true)
	if !ok {
		return changed("thing", t)
	}
	if same(j, t.Jobs[i]) {
		return thingIs(http.StatusOK, t)
	}
	t.Jobs = slices.Clone(t.Jobs)
	t.Jobs[i] = j
	return thingIs(http.StatusOK, st.put(t))
}

func (m *Module) place(r *http.Request, _ Caller, st *state, body map[string]any) answer {
	id := r.PathValue("id")
	if !isID(id) || roomNo(id) >= 0 {
		return wrongField("id")
	}
	if !text(1, 40, false)(body["name"]) {
		return wrongField("name")
	}
	if !maybe(body, "removed", isBool) {
		return wrongField("removed")
	}
	var was Place
	i := slices.IndexFunc(st.places, func(p Place) bool { return p.ID == id })
	if i >= 0 {
		was = st.places[i]
	}
	next := Place{ID: id, Name: Clean(body["name"].(string), false), ParentID: as[*string](body["parentId"]), Removed: body["removed"] == true, V: was.V}
	above := way(next.ParentID, st.places)
	if !orNull(isID)(body["parentId"]) || !st.known(next.ParentID) || len(above)+st.deep(id) > maxDeep ||
		slices.ContainsFunc(above, func(p Place) bool { return p.ID == id }) {
		return wrongField("parentId")
	}
	if i >= 0 {
		if same(was, next) {
			return answer{http.StatusOK, map[string]any{"place": was}}
		}
		if v, ok := version(body["v"]); !ok || v != was.V {
			return changed("place", was)
		}
	}
	if next.Removed && !st.empty(id) {
		return fail(http.StatusUnprocessableEntity, "not-empty")
	}
	if !next.Removed {
		st.revive(next.ParentID)
	}
	next.V++
	st.dirty[tblPlaces+"/"+id] = next
	status := http.StatusOK
	if i < 0 {
		status = http.StatusCreated
	}
	return answer{status, map[string]any{"place": next}}
}

func inPlace(at *string, id string) bool { return at != nil && *at == id }

// deep is how many places deep this one goes, itself included.
func (st *state) deep(id string) int {
	n := 0
	for _, p := range st.places {
		if !p.Removed && inPlace(p.ParentID, id) {
			n = max(n, st.deep(p.ID))
		}
	}
	return n + 1
}

func (st *state) empty(id string) bool {
	return !slices.ContainsFunc(st.things, func(t Thing) bool { return t.Removed == nil && inPlace(t.PlaceID, id) }) &&
		!slices.ContainsFunc(st.places, func(p Place) bool { return !p.Removed && inPlace(p.ParentID, id) })
}
