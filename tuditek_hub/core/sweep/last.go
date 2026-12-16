package sweep

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
)

// BK1: the hub remembers its last sweep next to the backups, so a restart or an add-on update does not forget it.
const lastFile = "last.json"

// staleAfter is how old the last sweep may be before it counts as missing: a day plus two hours of slack.
const staleAfter = 26 * time.Hour

// Last is what the health answer says about the last sweep.
type Last struct {
	At      time.Time `json:"at"`
	OK      bool      `json:"ok"`
	File    string    `json:"file,omitempty"`
	Size    int64     `json:"size,omitempty"`
	Restore string    `json:"restore"` // "ok", or the error text of the failed check
	Missing bool      `json:"missing"` // no sweep on record, or none in the last 26 hours
}

// record writes the result of a sweep run at now. A failed write is returned; the sweep itself still counts.
func record(dir string, now time.Time, checkErr error) error {
	l := Last{At: now, OK: checkErr == nil, Restore: "ok"}
	if checkErr != nil {
		l.Restore = checkErr.Error()
	}
	l.File = "sync-" + now.Format("2006-01-02") + ".sealed"
	if fi, err := os.Stat(filepath.Join(dir, l.File)); err == nil {
		l.Size = fi.Size()
	} else {
		l.File = ""
	}
	b, _ := json.Marshal(l)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, lastFile), b, 0o600)
}

// ReadLast returns the last sweep on record; Missing is set when there is none or it is older than 26 hours.
func ReadLast(dir string, now time.Time) Last {
	var l Last
	b, err := os.ReadFile(filepath.Join(dir, lastFile))
	if err != nil || json.Unmarshal(b, &l) != nil || now.Sub(l.At) > staleAfter {
		l.Missing = true
	}
	return l
}

// WatchMissing posts one Now line when no sweep ran in the last 26 hours (the hub was down at 05:00, or the folder is gone).
// The next passing sweep clears it. Run it at start-up.
func WatchMissing(f *feed.Feed, dir string, now time.Time) error {
	if !ReadLast(dir, now).Missing {
		return nil
	}
	return f.Post(cards.Card{
		ID:    itemID,
		Kind:  cards.KindMessage,
		Lane:  cards.LaneNow,
		Title: "No backup check in a day",
		Body:  "The hub has no backup check on record for the last 26 hours.",
	})
}

// Routes mounts GET /v1/health: the last sweep as JSON. It sits behind the same key check as every /v1 route.
func Routes(mux *http.ServeMux, dir string) {
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]Last{"sweep": ReadLast(dir, time.Now())})
	})
}
