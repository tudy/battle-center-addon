// Package sync is the hub's change feed: apps post their changes and read the ones they have not seen.
// The HTTP API is the battle-center add-on's, byte for byte.
package sync

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
)

// liveOnly are the tables of modules/things. They have their own calls with their own rules on who may see them, so a sync
// batch neither writes nor reads them, and the shadow's copy leaves them out: both ports use the live store.
var liveOnly = map[string]bool{"things": true, "thing_places": true, "thing_reminders": true}

// unsent are the hub's own notes that no app reads. source_cards was history until VF14; what is left of it goes at the next clean-up.
var unsent = map[string]bool{"meta": true, "source_cards": true}

// LiveOnly says whether a table stays in the live store and out of every sync.
func LiveOnly(table string) bool { return liveOnly[table] }

// Routes registers the three sync routes on mux and returns the guarded handler to serve.
// Every request needs a live device key, the shared token (while it is switched on), or the sign-in of Home Assistant's owner (if haURL is set).
// A device key sees what its person may see (people.Visible); the shared token and Home Assistant are the household owner and see everything.
// A nil dir means no filtering.
func Routes(mux *http.ServeMux, s *store.Store, token, haURL string, devices *auth.Devices, dir *people.Directory) http.Handler {
	isOwner := haOwner(haURL)
	// viewer is who asked: the person behind a live device key, else the household owner.
	// A device key enrolled for no person is the owner's own device (SC1), so it is the household too.
	viewer := func(header string) Viewer {
		key, _ := strings.CutPrefix(header, "Bearer ")
		if id, ok := whoDevice(devices, key); ok && dir != nil {
			if p, ok := dir.ByDevice(id); ok {
				return Viewer{Person: p.ID, Sole: dir.Sole()}
			}
		}
		_, device := whoDevice(devices, key)
		return Viewer{Household: true, House: device && dir != nil && len(dir.List()) > 0} // things.MayOpen draws the same line
	}
	reply := func(w http.ResponseWriter, v any, err error) {
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /v1/changes", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Changes []sent `json:"changes"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		v := viewer(r.Header.Get("Authorization"))
		for _, c := range body.Changes {
			if code, err := v.mayWrite(c.Table); err != nil {
				http.Error(w, err.Error(), code)
				return
			}
		}
		out, err := settle(s, v, body.Changes)
		if code := statusOf(err); err != nil && code != 500 {
			http.Error(w, err.Error(), code)
			return
		}
		reply(w, out, err)
	})
	mux.HandleFunc("GET /v1/changes", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		top, err := s.Newest()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		sendChanges(w, s, viewer(r.Header.Get("Authorization")), since, top)
	})
	mux.HandleFunc("GET /v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		ts, err := s.Tasks()
		reply(w, VisibleTasks(viewer(r.Header.Get("Authorization")), ts), err)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !devicesAllow(devices, token, r.Header.Get("Authorization")) {
			if !isOwner(auth.Bearer(r)) {
				http.Error(w, "unauthorized", 401)
				return
			}
			r = auth.AsOwner(r)
		}
		if devices != nil && devices.ReadOnly(auth.Bearer(r)) && !auth.ReadOnlyAllows(r) {
			http.Error(w, "this key is read-only", 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// sendChanges answers GET /v1/changes a page at a time, so ten years of rows take no more memory than a day of them.
func sendChanges(w http.ResponseWriter, s *store.Store, v Viewer, since, top int64) {
	cs, at, err := s.Page(since, top, store.PageSize)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	out := bufio.NewWriterSize(w, 64<<10)
	out.WriteString(`{"changes":[`)
	comma := ""
	for len(cs) > 0 {
		cs = slices.DeleteFunc(cs, func(c store.Change) bool { return unsent[c.Table] || LiveOnly(c.Table) })
		for _, c := range VisibleChanges(v, cs) {
			b, err := json.Marshal(c)
			if err != nil { // data that is not JSON: one such row must not stop every sync
				store.Skip(c)
				continue
			}
			out.WriteString(comma)
			if _, err := out.Write(b); err != nil {
				return // nobody is listening any more
			}
			comma = ","
		}
		if cs, at, err = s.Page(at, top, store.PageSize); err != nil {
			log.Printf("changes: %v", err)
			panic(http.ErrAbortHandler) // half an answer must not look like a whole one
		}
	}
	fmt.Fprintf(out, `],"hub":%q,"now":%d,"seq":%d}`+"\n", s.ID(), now().UnixMilli(), top)
	out.Flush()
}
