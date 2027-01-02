// Package replay writes the house recording (contract/home, "The recording"): one JSON line per event, one file per
// local day, kept 31 days. The recordings never leave the hub.
package replay

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
)

// Keep is how many days of recordings the sweep keeps.
const Keep = 31

// Recorder appends the recording. Feed it every mirror line (Line) and poll the mode (WatchMode).
type Recorder struct {
	dir  string
	tz   func() *time.Location
	keep func(entityID string, attrs map[string]any) bool // contract/home rule 5

	mu     sync.Mutex
	states map[string]mirror.Entity // recorded entities as last seen, to start each new file with a snapshot
	mode   string                   // last mode written; "" until the first write
	failed bool                     // the last write failed, and the log says so
}

// New records into dir. tz gives the hub's time zone (the file names and "local" use it); keep is contract/home rule 5.
func New(dir string, tz func() *time.Location, keep func(string, map[string]any) bool) *Recorder {
	return &Recorder{dir: dir, tz: tz, keep: keep, states: map[string]mirror.Entity{}}
}

// Line is the mirror subscriber: snapshot, state and tick lines. A snapshot (first connect or reconnect) is written in full.
func (r *Recorder) Line(l mirror.Line) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch l.Type {
	case "snapshot":
		r.states = map[string]mirror.Entity{}
		for _, e := range l.States {
			if r.keep(e.EntityID, e.Attributes) {
				r.states[e.EntityID] = e
			}
		}
		r.write(l.T, l.Local, map[string]any{"type": "snapshot", "states": r.list()})
	case "state":
		if !r.keep(l.EntityID, l.Attributes) {
			return
		}
		// Written before the state is applied, so a new file starts with the states as they were.
		r.write(l.T, l.Local, map[string]any{"type": "state", "entityId": l.EntityID, "state": l.State, "attributes": l.Attributes})
		if l.State == nil {
			delete(r.states, l.EntityID)
		} else {
			r.states[l.EntityID] = mirror.Entity{EntityID: l.EntityID, State: *l.State, Attributes: l.Attributes}
		}
	case "tick":
		r.write(l.T, l.Local, map[string]any{"type": "tick"})
	}
}

// WatchMode polls get every interval and writes a mode line when the mode changes, until ctx ends.
func (r *Recorder) WatchMode(ctx context.Context, get func() (string, error), every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if m, err := get(); err == nil {
				r.Mode(m, time.Now())
			}
		}
	}
}

// Mode writes a mode line at now if the mode differs from the last one written.
func (r *Recorder) Mode(mode string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if mode == r.mode {
		return
	}
	r.mode = mode
	r.write(now.UnixMilli(), now.In(r.location()).Format("15:04"), map[string]any{"type": "mode", "mode": mode})
}

// Sweep deletes the day files older than Keep days (by local day) and returns how many it removed.
func (r *Recorder) Sweep(now time.Time) (int, error) {
	entries, err := os.ReadDir(r.dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	loc := r.location()
	cutoff := now.In(loc).AddDate(0, 0, -Keep)
	cutoff = time.Date(cutoff.Year(), cutoff.Month(), cutoff.Day(), 0, 0, 0, 0, loc)
	removed := 0
	for _, e := range entries {
		m := dayFile.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		day, err := time.ParseInLocation("2006-01-02", m[1], loc)
		if err != nil || !day.Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(r.dir, e.Name())); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

var dayFile = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})\.jsonl$`)

func (r *Recorder) location() *time.Location {
	if r.tz == nil {
		return time.UTC
	}
	return r.tz()
}

func (r *Recorder) list() []mirror.Entity {
	out := make([]mirror.Entity, 0, len(r.states))
	for _, e := range r.states {
		out = append(out, e)
	}
	return out
}

// write appends one line to the file of its local day. A file that is new starts with a snapshot of the recorded states.
// Caller holds r.mu. A write error is logged once, until a write works again: the recording must never stop the hub.
func (r *Recorder) write(t int64, local string, fields map[string]any) {
	day := time.UnixMilli(t).In(r.location()).Format("2006-01-02")
	path := filepath.Join(r.dir, day+".jsonl")
	err := os.MkdirAll(r.dir, 0o700)
	var f *os.File
	if err == nil {
		f, err = os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	}
	if err != nil {
		if !r.failed {
			log.Printf("replay: the house is not being recorded: %v", err)
		}
		r.failed = true
		return
	}
	r.failed = false
	defer f.Close()
	if info, _ := f.Stat(); info != nil && info.Size() == 0 && fields["type"] != "snapshot" {
		r.writeLine(f, t, local, map[string]any{"type": "snapshot", "states": r.list()})
	}
	r.writeLine(f, t, local, fields)
}

func (r *Recorder) writeLine(f *os.File, t int64, local string, fields map[string]any) {
	fields["t"] = t
	fields["local"] = local
	b, err := json.Marshal(fields)
	if err != nil {
		return
	}
	f.Write(append(b, '\n'))
}
