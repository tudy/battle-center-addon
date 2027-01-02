// Package sweep is the daily check that last night's backup can be restored. It is the hub's only timer.
// A failure posts an item into Now; a pass clears the item from an earlier failure.
package sweep

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	_ "modernc.org/sqlite"
)

const itemID = "sweep-backup"

// Why no backup was made, where the card has its own words for it.
var (
	errNoKey   = errors.New("the hub has no key")
	errDamaged = errors.New("the store is damaged")
)

// Check makes tonight's copy of the store at storePath in backupDir and proves it: SQLite tests the store before and the opened copy
// after, and the copy must hold every row. Only then does it take the place of an earlier copy of the same day.
// With no key there is no copy: the backup folder is a shared one.
func Check(storePath, backupDir string, key []byte, now time.Time) error {
	if key == nil {
		return errNoKey
	}
	if _, err := os.Stat(storePath); err != nil {
		return fmt.Errorf("store file: %w", err)
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return fmt.Errorf("backup folder: %w", err)
	}
	src, err := open(storePath)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := healthy(src); err != nil {
		return fmt.Errorf("%w: %w", errDamaged, err)
	}
	// The plain copy stands beside the store, which is as plain, never in the backup folder.
	plain := storePath + ".copy"
	defer os.Remove(plain)
	if err := os.Remove(plain); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("backup copy: %w", err)
	}
	if _, err := src.Exec(`VACUUM INTO ?`, plain); err != nil { // one moment of the store, while the hub goes on writing
		return fmt.Errorf("backup copy: %w", err)
	}
	copied, err := testFile(plain)
	if err != nil {
		return fmt.Errorf("backup copy: %w", err)
	}
	backup := filepath.Join(backupDir, "sync-"+now.Format("2006-01-02")+".sealed")
	fresh := backup + ".new"
	defer os.Remove(fresh) // gone already once renamed
	if err := sealStore(plain, fresh, key); err != nil {
		return fmt.Errorf("backup copy: %w", err)
	}
	restored, err := countSealed(fresh, key)
	if err != nil {
		return fmt.Errorf("restore read: %w", err)
	}
	if restored != copied {
		return fmt.Errorf("restore has %d rows, the store had %d", restored, copied)
	}
	return os.Rename(fresh, backup)
}

// Sweep runs Check, backs up the files and reports the result into Now: a failure posts an item, a pass clears one left by an earlier failure.
// Old copies go only after a good one was made.
func Sweep(f *feed.Feed, storePath, backupDir string, key []byte, now time.Time) error {
	err := Check(storePath, backupDir, key, now)
	l := Last{At: now, Copy: err == nil}
	if err == nil {
		if perr := Prune(backupDir, keepBackups); perr != nil {
			err = fmt.Errorf("prune old backups: %w", perr)
		}
	}
	switch {
	case errors.Is(err, errNoKey):
		l.Why = whyKey
	case errors.Is(err, errDamaged):
		l.Why = whyDamaged
	}
	if key != nil {
		files, ferr := keepFiles(storePath, backupDir, key, now) // after the rows, so no row in the backup names a file it lacks
		if l.Files = files; err == nil && ferr != nil {
			l.Why = whyFiles
		}
		err = errors.Join(err, ferr)
	}
	if rerr := record(backupDir, l, err); rerr != nil && err == nil {
		err = rerr // a hub that cannot write its health note is not backing up either
	}
	if err != nil {
		return f.Post(card(l.Why, err.Error()))
	}
	return f.Clear(itemID)
}

const (
	whyKey     = "key"
	whyDamaged = "damaged"
	whyFiles   = "files"
)

// card says what went wrong and what it means.
func card(why, detail string) cards.Card {
	c := cards.Card{ID: itemID, Kind: cards.KindMessage, Lane: cards.LaneNow, Source: "Backup"}
	switch why {
	case whyKey:
		c.Title, c.Body = "Backup stopped: key missing", "Nothing is backed up until the Hub can read its key again. The copies from before are kept. ("+detail+")"
	case whyDamaged:
		c.Title, c.Body = "Backup stopped: the Hub's data is damaged", "The last good copies are kept and none is removed. ("+detail+")"
	case whyFiles:
		c.Title, c.Body = "A photo or paper needs a look", "Everything else is in tonight's backup. "+detail
	default:
		c.Title, c.Body = "Backup check failed", "Last night's backup did not restore: "+detail
	}
	return c
}

// catchUp is how long after its start the hub makes up a backup it was off for.
const catchUp = 10 * time.Minute

// Daily runs job once a day at hour (local time) until ctx ends. last is when it last ran: a run missed since is made up soon.
func Daily(ctx context.Context, hour int, last time.Time, job func()) {
	next := firstRun(time.Now(), last, hour)
	for {
		t := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
			job()
			next = nextRun(time.Now(), hour)
		}
	}
}

// firstRun is the next hour o'clock, or catchUp after now when the one before now was missed.
func firstRun(now, last time.Time, hour int) time.Time {
	next := nextRun(now, hour)
	if soon := now.Add(catchUp); last.Before(next.AddDate(0, 0, -1)) && soon.Before(next) {
		return soon
	}
	return next
}

// nextRun is the first hour o'clock strictly after now.
func nextRun(now time.Time, hour int) time.Time {
	next := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

func open(path string) (*sql.DB, error) {
	// busy_timeout: the hub may be writing while the copy runs; wait rather than fail.
	return sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
}

// healthy lets SQLite test the database itself.
func healthy(db *sql.DB) error {
	var says string
	if err := db.QueryRow(`PRAGMA quick_check(1)`).Scan(&says); err != nil {
		return err
	}
	if says != "ok" {
		return errors.New(says)
	}
	return nil
}

// testFile opens the plain copy at path, tests it and counts its rows.
func testFile(path string) (n int64, err error) {
	db, err := open(path)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	if err := healthy(db); err != nil {
		return 0, err
	}
	err = db.QueryRow(`SELECT COUNT(*) FROM changes`).Scan(&n)
	return n, err
}
