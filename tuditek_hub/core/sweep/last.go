package sweep

import (
	"context"
	"encoding/json"
	"log"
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
	Files   int       `json:"files"`   // photos, papers and shares the backup holds
	Restore string    `json:"restore"` // "ok", or the error text of the failed check
	Copy    bool      `json:"copy"`    // the rows were copied, and the copy opened and passed its test
	Why     string    `json:"why,omitempty"`
	Missing bool      `json:"missing"` // no sweep on record, or none in the last 26 hours
}

// record writes the result of a sweep. A failed write is returned; the sweep itself still counts.
func record(dir string, l Last, checkErr error) error {
	l.OK, l.Restore = checkErr == nil, "ok"
	if checkErr != nil {
		l.Restore = checkErr.Error()
	}
	l.File = "sync-" + l.At.Format("2006-01-02") + ".sealed"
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

// MadeAt reports whether this is the sweep run at now and its copy of the rows is good.
func (l Last) MadeAt(now time.Time) bool { return l.Copy && l.At.Equal(now) }

// startedFile holds the first start; a fresh install is not missing a sweep until 26 hours after it.
const startedFile = "started"

// MarkStart writes the first start into dir. It does nothing once the file exists.
func MarkStart(dir string, now time.Time) error {
	if _, err := os.Stat(filepath.Join(dir, startedFile)); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, startedFile), []byte(now.Format(time.RFC3339)), 0o600)
}

// ReadLast returns the last sweep on record. Missing is set when the record is older than 26 hours; with no record,
// it is set only once 26 hours have passed since the first start.
// shortcut: a lost backup folder also loses the start marker; Watch writes a new one within the hour, so the alarm comes 26 h after the loss, not 26 h after the last sweep. Upgrade by keeping the marker next to the store.
func ReadLast(dir string, now time.Time) Last {
	var l Last
	if b, err := os.ReadFile(filepath.Join(dir, lastFile)); err == nil && json.Unmarshal(b, &l) == nil {
		l.Missing = now.Sub(l.At) > staleAfter
		return l
	}
	if b, err := os.ReadFile(filepath.Join(dir, startedFile)); err == nil {
		if at, err := time.Parse(time.RFC3339, string(b)); err == nil {
			l.Missing = now.Sub(at) > staleAfter
		}
	}
	return l
}

// Watch checks for a missing sweep at start-up and then every hour, until ctx ends.
func Watch(ctx context.Context, f *feed.Feed, dir string) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		now := time.Now()
		if err := MarkStart(dir, now); err != nil {
			log.Printf("backup start mark: %v", err)
		}
		if err := WatchMissing(f, dir, now); err != nil {
			log.Printf("backup watch: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// WatchMissing posts one Now line when no sweep ran in the last 26 hours (the hub was down at 05:00, or the folder is gone).
// The next passing sweep clears it. Watch runs it at start-up and every hour.
func WatchMissing(f *feed.Feed, dir string, now time.Time) error {
	if !ReadLast(dir, now).Missing {
		return nil
	}
	return f.Post(missingCard())
}

func missingCard() cards.Card {
	return cards.Card{
		ID:    itemID,
		Kind:  cards.KindMessage,
		Lane:  cards.LaneNow,
		Title: "No backup check in a day",
		Body:  "The hub has no backup check on record for the last 26 hours.",
	}
}

// Cards gives the apps the same warning: they read the cards, while the hub's own page reads the feed Sweep posts to.
func Cards(dir string) cards.Source {
	return func(now time.Time) []cards.Card {
		switch l := ReadLast(dir, now); {
		case l.Missing:
			return []cards.Card{missingCard()}
		case l.At.IsZero() || l.OK:
			return nil
		default:
			c := card(l.Why, l.Restore)
			c.UpdatedAt = l.At.UnixMilli()
			return []cards.Card{c}
		}
	}
}

// Routes mounts GET /v1/health: the last sweep as JSON. It sits behind the same key check as every /v1 route.
func Routes(mux *http.ServeMux, dir string) {
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]Last{"sweep": ReadLast(dir, time.Now())})
	})
}
