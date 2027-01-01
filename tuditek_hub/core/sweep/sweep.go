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

// Check copies the store at storePath into backupDir, restores that copy into a scratch file, and compares
// the row counts. The store only grows, so the live store must hold at least as many rows as the copy.
func Check(storePath, backupDir string, key []byte, now time.Time) error {
	if _, err := os.Stat(storePath); err != nil {
		return fmt.Errorf("store file: %w", err)
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return fmt.Errorf("backup folder: %w", err)
	}
	backup := filepath.Join(backupDir, "sync-"+now.Format("2006-01-02")+".sealed")
	if err := os.Remove(backup); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("backup: %w", err)
	}

	src, err := open(storePath)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := writeSealed(src, backup, key); err != nil {
		return fmt.Errorf("backup copy: %w", err)
	}
	backupRows, err := countSealed(backup, key)
	if err != nil {
		return fmt.Errorf("backup read: %w", err)
	}
	liveRows, err := rows(src)
	if err != nil {
		return fmt.Errorf("store count: %w", err)
	}
	if liveRows < backupRows {
		return fmt.Errorf("backup has %d rows, store has %d", backupRows, liveRows)
	}

	// Restore: open the sealed backup with the key and read its rows back.
	restored, err := countSealed(backup, key)
	if err != nil {
		return fmt.Errorf("restore read: %w", err)
	}
	if restored != backupRows {
		return fmt.Errorf("restore has %d rows, backup has %d", restored, backupRows)
	}
	return nil
}

// Sweep runs Check, backs up the files and reports the result into Now: a failure posts an item, a pass clears one left by an earlier failure.
func Sweep(f *feed.Feed, storePath, backupDir string, key []byte, now time.Time) error {
	err := Check(storePath, backupDir, key, now)
	if err == nil {
		if perr := Prune(backupDir, keepBackups); perr != nil {
			err = fmt.Errorf("prune old backups: %w", perr)
		}
	}
	files, ferr := keepFiles(storePath, backupDir, key, now) // after the rows, so no row in the backup names a file it lacks
	err = errors.Join(err, ferr)
	if rerr := record(backupDir, now, files, err); rerr != nil && err == nil {
		err = rerr // a hub that cannot write its health note is not backing up either
	}
	if err != nil {
		return f.Post(cards.Card{
			ID:    itemID,
			Kind:  cards.KindMessage,
			Lane:  cards.LaneNow,
			Title: "Backup check failed",
			Body:  "Last night's backup did not restore: " + err.Error(),
		})
	}
	return f.Clear(itemID)
}

// Daily runs job once a day at hour (local time) until ctx ends.
func Daily(ctx context.Context, hour int, job func()) {
	for {
		t := time.NewTimer(time.Until(nextRun(time.Now(), hour)))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
			job()
		}
	}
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

func rows(db *sql.DB) (int64, error) {
	var n int64
	err := db.QueryRow(`SELECT COUNT(*) FROM changes`).Scan(&n)
	return n, err
}
