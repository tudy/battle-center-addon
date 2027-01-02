package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"sync"

	_ "modernc.org/sqlite"
)

type Change struct {
	Table     string          `json:"table"`
	ID        string          `json:"id"`
	UpdatedAt int64           `json:"updatedAt"`
	DeviceID  string          `json:"deviceId"`
	Deleted   bool            `json:"deleted"`
	Data      json.RawMessage `json:"data"`
}

// Store keeps the change log: every change with an increasing seq. The table "current" names the newest change of each row,
// so a read costs what the rows are, not what their history is. Compact drops old history.
type Store struct {
	db *sql.DB
	id string

	mu      sync.Mutex
	watches []func(cs []Change, seq int64)
}

// Watch calls fn after each Add with the changes that were new, and the newest seq. fn must not block: the writer waits for it.
func (s *Store) Watch(fn func(cs []Change, seq int64)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watches = append(s.watches, fn)
}

// schema: the trigger keeps "current" right whoever writes the log, an older hub on the same file included.
const schema = `
CREATE TABLE IF NOT EXISTS changes (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  tbl TEXT NOT NULL, id TEXT NOT NULL, updated_at INTEGER NOT NULL,
  device_id TEXT NOT NULL, deleted INTEGER NOT NULL, data TEXT NOT NULL,
  UNIQUE (tbl, id, updated_at, device_id)
);
CREATE TABLE IF NOT EXISTS hub (id TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS state (id TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS current (
  tbl TEXT NOT NULL, id TEXT NOT NULL, seq INTEGER NOT NULL, updated_at INTEGER NOT NULL, device_id TEXT NOT NULL,
  PRIMARY KEY (tbl, id)
) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS keep_current AFTER INSERT ON changes BEGIN
  INSERT INTO current (tbl,id,seq,updated_at,device_id) SELECT NEW.tbl,NEW.id,NEW.seq,NEW.updated_at,NEW.device_id
    WHERE NOT EXISTS (SELECT 1 FROM current WHERE tbl=NEW.tbl AND id=NEW.id);
  UPDATE current SET seq=NEW.seq, updated_at=NEW.updated_at, device_id=NEW.device_id
    WHERE tbl=NEW.tbl AND id=NEW.id AND (NEW.updated_at,NEW.device_id) > (updated_at,device_id);
END`

// fillCurrent names the newest change of every row of a store from before "current". SQLite gives the other columns of the row that holds the MAX.
const fillCurrent = `
INSERT INTO current (tbl,id,seq,updated_at,device_id)
  SELECT tbl,id,seq,updated_at,MAX(device_id) FROM changes c
  WHERE updated_at=(SELECT MAX(updated_at) FROM changes d WHERE d.tbl=c.tbl AND d.id=c.id) GROUP BY tbl,id`

// Nameless as a path opens an empty store in a temporary file without a name, which is gone with the process. ("" would not do:
// the driver takes the settings after it for a file name.)
const Nameless = "file:"

func OpenStore(path string) (*Store, error) {
	// busy_timeout: the nightly copy reads the file too; wait, don't refuse a write. WAL: a reader never holds a writer up.
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	id, err := prepare(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, id: id}, nil
}

// prepare makes what the file lacks, whole or not at all, and returns the log's id.
func prepare(db *sql.DB) (id string, err error) {
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return "", err
	}
	var empty bool
	if err := tx.QueryRow(`SELECT NOT EXISTS (SELECT 1 FROM current)`).Scan(&empty); err != nil {
		return "", err
	}
	if empty {
		if _, err := tx.Exec(fillCurrent); err != nil {
			return "", err
		}
	}
	// UXA2d: a new change log gets a new id, so a device holding a seq of an old one pulls from 0 again.
	if err = tx.QueryRow(`SELECT id FROM hub LIMIT 1`).Scan(&id); err == sql.ErrNoRows {
		b := make([]byte, 8)
		rand.Read(b)
		id = hex.EncodeToString(b)
		_, err = tx.Exec(`INSERT INTO hub (id) VALUES (?)`, id)
	}
	if err != nil {
		return "", err
	}
	return id, tx.Commit()
}

// ID names this change log: kept with the data on disk, new for each in-memory store (the shadow hub after a restart).
func (s *Store) ID() string { return s.id }

func (s *Store) Close() error { return s.db.Close() }

// Add stores the changes (an exact repeat is ignored) and returns the newest seq.
func (s *Store) Add(cs []Change) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	add, err := tx.Prepare(`INSERT OR IGNORE INTO changes (tbl,id,updated_at,device_id,deleted,data) VALUES (?,?,?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer add.Close()
	fresh := make([]Change, 0, len(cs))
	for _, c := range cs {
		data := string(c.Data)
		if data == "" {
			data = "null"
		}
		res, err := add.Exec(c.Table, c.ID, c.UpdatedAt, c.DeviceID, c.Deleted, data)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			fresh = append(fresh, c)
		}
	}
	seq, err := newest(tx)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if len(fresh) > 0 {
		s.mu.Lock()
		watches := s.watches
		s.mu.Unlock()
		for _, fn := range watches {
			fn(fresh, seq)
		}
	}
	return seq, nil
}

// At returns the stored change with c's table, id, time and device, if there is one.
func (s *Store) At(c Change) (Change, bool, error) {
	var data string
	err := s.db.QueryRow(`SELECT deleted,data FROM changes WHERE tbl=? AND id=? AND updated_at=? AND device_id=?`,
		c.Table, c.ID, c.UpdatedAt, c.DeviceID).Scan(&c.Deleted, &data)
	if err == sql.ErrNoRows {
		return Change{}, false, nil
	}
	c.Data = json.RawMessage(data)
	return c, err == nil, err
}

// newest is the highest seq ever given. It never goes back, also when Compact drops the last change: a device that sees it
// go back takes the log for a new one.
func newest(q interface {
	QueryRow(string, ...any) *sql.Row
}) (int64, error) {
	var seq int64
	err := q.QueryRow(`SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name='changes'),0)`).Scan(&seq)
	return seq, err
}

// Newest is the log's highest seq.
func (s *Store) Newest() (int64, error) { return newest(s.db) }

// Since returns changes with seq > since in seq order, and the newest seq. It holds them all in memory: for a whole log use Page.
func (s *Store) Since(since int64) ([]Change, int64, error) {
	top, err := newest(s.db) // before the rows: what is written in between comes next time
	if err != nil {
		return nil, 0, err
	}
	cs, _, err := s.Page(since, top, -1)
	return cs, top, err
}

// PageSize is how many changes a reader of the whole log takes at a time.
const PageSize = 1000

// Page returns the first n changes with since < seq <= top in seq order, and the seq of the last one (since when there is none).
func (s *Store) Page(since, top int64, n int) ([]Change, int64, error) {
	rows, err := s.db.Query(`SELECT tbl,id,updated_at,device_id,deleted,data,seq FROM changes WHERE seq > ? AND seq <= ? ORDER BY seq LIMIT ?`, since, top, n)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Change{}
	for rows.Next() {
		c, err := scan(rows, &since)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, c)
	}
	return out, since, rows.Err()
}

// scan reads tbl,id,updated_at,device_id,deleted,data and then more.
func scan(row interface{ Scan(...any) error }, more ...any) (Change, error) {
	var c Change
	var data string
	err := row.Scan(append([]any{&c.Table, &c.ID, &c.UpdatedAt, &c.DeviceID, &c.Deleted, &data}, more...)...)
	c.Data = json.RawMessage(data)
	return c, err
}

// Changed names the tables with a change after since, and the newest seq.
func (s *Store) Changed(since int64) (map[string]bool, int64, error) {
	top, err := newest(s.db)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(`SELECT DISTINCT tbl FROM changes WHERE seq > ? AND seq <= ?`, since, top)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, 0, err
		}
		out[t] = true
	}
	return out, top, rows.Err()
}

// Tasks returns the data of each non-deleted task whose change is the newest (updatedAt, then deviceId).
func (s *Store) Tasks() ([]json.RawMessage, error) {
	cs, err := s.Latest("tasks")
	out := []json.RawMessage{}
	for _, c := range cs {
		if !c.Deleted {
			out = append(out, c.Data)
		}
	}
	return out, err
}

const newestRows = `SELECT c.tbl,c.id,c.updated_at,c.device_id,c.deleted,c.data FROM current k JOIN changes c ON c.seq=k.seq WHERE k.tbl=?`

// Latest returns the newest change of each id in table, deleted ones included, in seq order. The feed reads with it.
func (s *Store) Latest(tbl string) ([]Change, error) {
	rows, err := s.db.Query(newestRows+` ORDER BY k.seq`, tbl)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Change{}
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Current returns the newest change of one row, a deleted one included, if there is one.
func (s *Store) Current(tbl, id string) (Change, bool, error) {
	c, err := scan(s.db.QueryRow(newestRows+` AND k.id=?`, tbl, id))
	if err == sql.ErrNoRows {
		return Change{}, false, nil
	}
	return c, err == nil, err
}

var skipped sync.Map // table, id and time of each bad row already logged

// Skip logs, once, that a reader left out a row whose data it cannot read: one bad row must not take a page down.
// The reason is not logged, because it may hold what the row says.
func Skip(c Change) {
	if _, told := skipped.LoadOrStore(fmt.Sprintf("%s %s %d", c.Table, c.ID, c.UpdatedAt), true); !told {
		log.Printf("%s %s: the row can't be read and is left out", c.Table, c.ID)
	}
}

// SaveState keeps data under id, over what was there. It is for what only its newest value matters of: it is in no log and no sync.
func (s *Store) SaveState(id string, data []byte) error {
	_, err := s.db.Exec(`INSERT INTO state (id,data) VALUES (?,?) ON CONFLICT (id) DO UPDATE SET data=excluded.data`, id, string(data))
	return err
}

const joined = "joined/" // + the key of an edit core/sync has dealt with

// Joined says whether Join wrote this key down.
func (s *Store) Joined(key string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM state WHERE id=?)`, joined+key).Scan(&n)
	return n == 1, err
}

// Join writes down which edits were dealt with, so the same one sent again does nothing. Compact drops them after 30 days.
func (s *Store) Join(keys []string, at int64) error {
	if len(keys) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, k := range keys {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO state (id,data) VALUES (?,?)`, joined+k, at); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// States returns everything SaveState kept under an id that starts with prefix, by the rest of the id.
func (s *Store) States(prefix string) (map[string][]byte, error) {
	rows, err := s.db.Query(`SELECT substr(id,length(?1)+1),data FROM state WHERE substr(id,1,length(?1))=?1`, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]byte{}
	for rows.Next() {
		var id, data string
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		out[id] = []byte(data)
	}
	return out, rows.Err()
}

// Seen reports whether a change with this table and id was written at or after since (epoch milliseconds).
func (s *Store) Seen(tbl, id string, since int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM current WHERE tbl=? AND id=? AND updated_at>=?)`, tbl, id, since).Scan(&n)
	return n == 1, err
}
