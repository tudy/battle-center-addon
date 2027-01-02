package store

import (
	"database/sql"
	"time"
)

const (
	keepOld    = 90 * 24 * time.Hour  // an older version of a row, from the day a newer one replaced it
	keepGone   = 365 * 24 * time.Hour // what is removed, and the hub's own notes
	clockAhead = 2 * time.Minute      // as core/sync's door allows
)

// clean is what Compact does besides older versions. Each takes the moment as :now and as times before it. Only tables the hub
// alone writes lose whole rows. A row that a person made and removed stays as a removed row, because a phone that was away
// sends its rows again and would bring it back.
var clean = []string{
	// The PC's cards are a state now (core/sources), and were history: about 24 MB a day.
	`DELETE FROM changes WHERE tbl='source_cards'`,
	// Keys of actions count for 7 days (core/actions). What the PC was asked to do counts for 2 minutes (core/sources).
	`DELETE FROM changes WHERE tbl='action_key' AND updated_at < :month`,
	`DELETE FROM changes WHERE tbl='pc_queue' AND updated_at < :old`,
	`DELETE FROM changes WHERE tbl='action_log' AND updated_at < :gone`,
	// W9: a message goes after 12 months (modules/inbox removes it), so what it said goes too, at once.
	`DELETE FROM changes WHERE tbl IN ('inbox_messages','inbox_replies') AND EXISTS (
	   SELECT 1 FROM current k JOIN changes c ON c.seq=k.seq WHERE k.tbl=changes.tbl AND k.id=changes.id AND c.deleted AND k.seq<>changes.seq)`,
	`DELETE FROM changes WHERE tbl IN ('inbox_messages','inbox_replies') AND deleted AND updated_at < :gone`,
	// Cards that were cleared, dealt with, or only told something in the Log; then the note that a card was dealt with.
	`DELETE FROM changes WHERE tbl='feed' AND id IN (
	   SELECT k.id FROM current k JOIN changes c ON c.seq=k.seq
	     LEFT JOIN current dk ON dk.tbl='feed_done' AND dk.id=k.id LEFT JOIN changes d ON d.seq=dk.seq
	   WHERE k.tbl='feed' AND k.updated_at < :gone AND (c.deleted
	     OR CASE WHEN json_valid(c.data) THEN c.data->>'lane'='log' END OR CASE WHEN json_valid(d.data) THEN d.data->>'version' >= k.updated_at END))`,
	`DELETE FROM changes WHERE tbl='feed_done' AND updated_at < :gone AND NOT EXISTS (SELECT 1 FROM changes f WHERE f.tbl='feed' AND f.id=changes.id)`,
	// A task removed a year ago stays removed, without its words.
	`UPDATE changes SET data=json_set(data,'$.title','','$.notes',NULL) WHERE tbl='tasks' AND deleted AND updated_at < :gone
	   AND CASE WHEN json_valid(data) THEN json_type(data)='object' AND (data->>'title' <> '' OR data->>'notes' <> '') END`,
	// Edits dealt with (contract/live rule 19).
	`DELETE FROM state WHERE id LIKE 'joined/%' AND CAST(data AS INTEGER) < :month`,
	// Older versions.
	`DELETE FROM changes WHERE EXISTS (SELECT 1 FROM changes d WHERE d.tbl=changes.tbl AND d.id=changes.id
	   AND (d.updated_at,d.device_id) > (changes.updated_at,changes.device_id) AND d.updated_at < :old)`,
	`DELETE FROM current WHERE NOT EXISTS (SELECT 1 FROM changes c WHERE c.seq=current.seq)`,
}

// Compact drops the history nobody needs any more, whole or not at all, and returns how many changes went. The newest version of
// every row a person made always stays. Call it only right after a copy of the store was made and tested (core/sweep).
func (s *Store) Compact(now time.Time) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var before, after int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM changes`).Scan(&before); err != nil {
		return 0, err
	}
	if err := mendFuture(tx, now); err != nil {
		return 0, err
	}
	ago := func(name string, d time.Duration) any { return sql.Named(name, now.Add(-d).UnixMilli()) }
	for _, q := range clean {
		if _, err := tx.Exec(q, ago("old", keepOld), ago("gone", keepGone), ago("month", 30*24*time.Hour)); err != nil {
			return 0, err
		}
	}
	if err := tx.QueryRow(`SELECT COUNT(*) FROM changes`).Scan(&after); err != nil {
		return 0, err
	}
	return before - after, tx.Commit()
}

// mendFuture gives a change from a clock that ran ahead (stored before the door looked at clocks) the time it came in: that of the
// newest change before it in the log. Otherwise it beats every later edit until its time has come.
func mendFuture(tx *sql.Tx, now time.Time) error {
	ahead := now.Add(clockAhead).UnixMilli()
	rows, err := tx.Query(`SELECT seq,tbl,id,device_id FROM changes WHERE updated_at > ? ORDER BY seq`, ahead)
	if err != nil {
		return err
	}
	defer rows.Close()
	type change struct {
		seq             int64
		tbl, id, device string
	}
	var late []change
	for rows.Next() {
		var c change
		if err := rows.Scan(&c.seq, &c.tbl, &c.id, &c.device); err != nil {
			return err
		}
		late = append(late, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range late {
		var at int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(updated_at),0) FROM changes WHERE seq < ? AND updated_at <= ?`, c.seq, ahead).Scan(&at); err != nil {
			return err
		}
		// Above its own older versions, and not in the place of another change.
		for taken := true; taken; {
			at++
			if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM changes WHERE tbl=? AND id=? AND device_id=? AND updated_at=?)`, c.tbl, c.id, c.device, at).Scan(&taken); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE changes SET updated_at=? WHERE seq=?`, at, c.seq); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM current WHERE tbl=? AND id=?`, c.tbl, c.id); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO current (tbl,id,seq,updated_at,device_id) SELECT tbl,id,seq,updated_at,device_id FROM changes
			WHERE tbl=? AND id=? ORDER BY updated_at DESC, device_id DESC LIMIT 1`, c.tbl, c.id); err != nil {
			return err
		}
	}
	return nil
}
