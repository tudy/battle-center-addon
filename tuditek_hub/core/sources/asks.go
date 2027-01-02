package sources

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/tudy/tuditek-hub/core/search"
)

// VX1: the phone's search also finds files on the PC. The hub holds no file names: it passes the words to the PC that is
// listening and waits a moment (contract/pc, "What the PC is asked"). Nothing of it is stored.
const (
	askWait    = time.Second      // a search waits this long for the PC, then answers without it
	earsOpen   = 3 * time.Second  // a PC that listened this lately is back in a moment
	holdMost   = 25 * time.Second // the PC's listening call is held this long
	maxAnswer  = 256 << 10
	maxFiles   = 50
	maxPathLen = 1024
)

// ask is one question on its way to the PC, and the road back.
type ask struct {
	ID     string `json:"id"`
	Q      string `json:"q"`
	Limit  int    `json:"limit"`
	device string
	back   chan answer
}

// file is one hit as the PC sends it.
type file struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Where string `json:"where"`
	At    int64  `json:"at"`
}

type answer struct {
	Total int    `json:"total"`
	Files []file `json:"files"`
}

// listen is GET /v1/pc/asks: held until there is a question, or 204 when the time is up.
func (m *Sources) listen(w http.ResponseWriter, r *http.Request) {
	device, ok := m.who(w, r, r.URL.Query().Get("device"))
	if !ok {
		return
	}
	m.mu.Lock()
	_, pc := m.posts[device]
	m.mu.Unlock()
	if !pc { // the questions are what somebody searches for: only for a device that is a PC here
		http.Error(w, "only a PC that sent its cards may listen", 403)
		return
	}
	hold := holdMost
	if n, err := strconv.Atoi(r.URL.Query().Get("wait")); err == nil && n >= 0 {
		hold = min(time.Duration(n)*time.Second, holdMost)
	}
	done := time.NewTimer(hold)
	defer done.Stop()
	m.listened()
	defer m.listened()
	select {
	case a := <-m.asks:
		m.mu.Lock()
		a.device = device
		m.open[a.ID] = a
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(a)
	case <-done.C:
		w.WriteHeader(http.StatusNoContent)
	case <-r.Context().Done():
	}
}

func (m *Sources) listened() { m.mu.Lock(); m.ears = m.now(); m.mu.Unlock() }

// answered is POST /v1/pc/asks/{id}. An answer nobody waits for any more is 404, which the PC ignores.
func (m *Sources) answered(w http.ResponseWriter, r *http.Request) {
	device, ok := m.who(w, r, "pc") // the key says who it is; the name is not read
	if !ok {
		return
	}
	var body answer
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAnswer)).Decode(&body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	for _, f := range body.Files {
		if f.Path == "" || f.Name == "" || utf8.RuneCountInString(f.Path) > maxPathLen {
			http.Error(w, "a file needs a name and a path", 400)
			return
		}
	}
	id := r.PathValue("id")
	m.mu.Lock()
	a := m.open[id]
	if a != nil && (m.Caller == nil || a.device == device) {
		delete(m.open, id)
	} else {
		a = nil
	}
	m.mu.Unlock()
	if a == nil {
		http.Error(w, "no such question", 404)
		return
	}
	a.back <- body // has room for one, and only one call gets here
	w.WriteHeader(http.StatusNoContent)
}

// Files asks the PC for files whose name fits q: the search's last group. Nil when no PC listens, when it is late, when
// nothing was found, and on a screen of the house: what is on the PC is its owner's.
// shortcut: in a home with more people nobody gets it, as the hub does not say whose PC it is; ask the device's person when a second one joins.
func (m *Sources) Files(r *http.Request, q string, v search.Viewer) *search.Group {
	if v.House || !(v.Sole || v.All) || !search.Asks(q) {
		return nil
	}
	a := &ask{ID: fmt.Sprintf("ask-%d", m.stamp()), Q: search.Cut(q), Limit: min(v.Limit, maxFiles), back: make(chan answer, 1)}
	late := time.NewTimer(askWait)
	defer late.Stop()
	select {
	case m.asks <- a: // a PC is listening
	default:
		m.mu.Lock()
		near := m.now().Sub(m.ears) < earsOpen
		m.mu.Unlock()
		if !near {
			return nil
		}
		select {
		case m.asks <- a:
		case <-late.C:
			return nil
		case <-r.Context().Done():
			return nil
		}
	}
	defer func() { m.mu.Lock(); delete(m.open, a.ID); m.mu.Unlock() }()
	select {
	case got := <-a.back:
		if len(got.Files) == 0 {
			return nil
		}
		g := &search.Group{Group: "files", Total: max(got.Total, len(got.Files))}
		for _, f := range got.Files[:min(len(got.Files), a.Limit)] {
			g.Hits = append(g.Hits, search.Hit{Doc: search.Doc{ID: f.Path, Group: "files", Table: "pc_files", Title: f.Name, Subtitle: f.Where, UpdatedAt: f.At, Untrusted: true}})
		}
		return g
	case <-late.C:
	case <-r.Context().Done():
	}
	return nil
}
