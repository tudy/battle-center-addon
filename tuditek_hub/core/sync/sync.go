// Package sync is the hub's change feed: apps post their changes and read the ones they have not seen.
// The HTTP API is the battle-center add-on's, byte for byte.
package sync

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
)

// haAuth accepts a header if Home Assistant accepts the same Bearer token.
// Good answers are cached for 5 minutes so each sync costs HA nothing.
func haAuth(haURL string) func(string) bool {
	var mu sync.Mutex
	ok := map[string]time.Time{}
	client := &http.Client{Timeout: 5 * time.Second}
	return func(auth string) bool {
		mu.Lock()
		until, hit := ok[auth]
		mu.Unlock()
		if hit && time.Now().Before(until) {
			return true
		}
		good := false
		for _, u := range strings.Fields(haURL) { // first address that answers decides
			req, _ := http.NewRequest("GET", u+"/api/", nil)
			req.Header.Set("Authorization", auth)
			r, err := client.Do(req)
			if err != nil {
				continue
			}
			r.Body.Close()
			good = r.StatusCode == 200
			break
		}
		if !good {
			return false
		}
		mu.Lock()
		for k, t := range ok { // drop expired tokens so the map stays small
			if time.Now().After(t) {
				delete(ok, k)
			}
		}
		ok[auth] = time.Now().Add(5 * time.Minute)
		mu.Unlock()
		return true
	}
}

// hubOnly are tables only the hub writes (sources: the PC queue and its cards); a device's sync batch cannot write them.
// It can read them; the liveOnly ones it cannot.
var hubOnly = map[string]bool{"pc_queue": true, "source_cards": true}

// liveOnly are the tables of modules/things. They have their own calls with their own rules on who may see them, so a sync
// batch neither writes nor reads them, and the shadow's copy leaves them out: both ports use the live store.
var liveOnly = map[string]bool{"things": true, "thing_places": true, "thing_reminders": true}

// LiveOnly says whether a table stays in the live store and out of every sync.
func LiveOnly(table string) bool { return liveOnly[table] }

// Routes registers the three sync routes on mux and returns the guarded handler to serve.
// Every request needs a live device key, the shared token (while it is switched on), or a token Home Assistant accepts (if haURL is set).
// A device key sees what its person may see (people.Visible); the shared token and Home Assistant are the household owner and see everything.
// A nil dir means no filtering.
func Routes(mux *http.ServeMux, s *store.Store, token, haURL string, devices *auth.Devices, dir *people.Directory) http.Handler {
	check := haAuth(haURL)
	allowed := func(header string) bool {
		if devicesAllow(devices, token, header) {
			return true
		}
		return haURL != "" && len(header) > 7 && strings.HasPrefix(header, "Bearer ") && check(header)
	}
	// viewer is who asked: the person behind a live device key, else the household owner.
	// A device key enrolled for no person is the owner's own device (SC1), so it is the household too.
	viewer := func(header string) Viewer {
		key, _ := strings.CutPrefix(header, "Bearer ")
		if id, ok := whoDevice(devices, key); ok && dir != nil {
			if p, ok := dir.ByDevice(id); ok {
				return Viewer{Person: p.ID, Sole: dir.Sole()}
			}
		}
		return Viewer{Household: true}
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
			Changes []store.Change `json:"changes"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		owner := viewer(r.Header.Get("Authorization")).owner()
		for i, c := range body.Changes {
			if hubOnly[c.Table] || LiveOnly(c.Table) {
				http.Error(w, c.Table+" is written by the hub only", 403) // HB21: the PC queue and cards come from the hub's own door
				return
			}
			c, err := stampOwner(c, owner)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			body.Changes[i] = c
		}
		changes, err := runChecks(s, body.Changes)
		if err != nil {
			http.Error(w, err.Error(), statusOf(err))
			return
		}
		seq, err := s.Add(changes)
		reply(w, map[string]int64{"seq": seq}, err)
	})
	mux.HandleFunc("GET /v1/changes", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		cs, seq, err := s.Since(since)
		out := cs[:0]
		for _, c := range cs {
			if c.Table != "meta" && !LiveOnly(c.Table) { // the hub's own bookkeeping (e.g. meta/imported) never goes to the apps
				out = append(out, c)
			}
		}
		reply(w, map[string]any{"seq": seq, "hub": s.ID(), "changes": VisibleChanges(viewer(r.Header.Get("Authorization")), out)}, err)
	})
	mux.HandleFunc("GET /v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		ts, err := s.Tasks()
		reply(w, VisibleTasks(viewer(r.Header.Get("Authorization")), ts), err)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed(r.Header.Get("Authorization")) {
			http.Error(w, "unauthorized", 401)
			return
		}
		if devices != nil && devices.ReadOnly(auth.Bearer(r)) && !auth.ReadOnlyAllows(r) {
			http.Error(w, "this key is read-only", 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
