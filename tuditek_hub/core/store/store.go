package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"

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

// Store keeps every change with an increasing seq; it holds no sync logic beyond the tasks view.
type Store struct {
	db *sql.DB
	id string
}

func OpenStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS changes (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  tbl TEXT NOT NULL, id TEXT NOT NULL, updated_at INTEGER NOT NULL,
  device_id TEXT NOT NULL, deleted INTEGER NOT NULL, data TEXT NOT NULL,
  UNIQUE (tbl, id, updated_at, device_id)
);
CREATE TABLE IF NOT EXISTS hub (id TEXT NOT NULL)`)
	if err != nil {
		db.Close()
		return nil, err
	}
	// UXA2d: a new change log gets a new id, so a device holding a seq of an old one pulls from 0 again.
	var id string
	if err = db.QueryRow(`SELECT id FROM hub LIMIT 1`).Scan(&id); err == sql.ErrNoRows {
		b := make([]byte, 8)
		rand.Read(b)
		id = hex.EncodeToString(b)
		_, err = db.Exec(`INSERT INTO hub (id) VALUES (?)`, id)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, id: id}, nil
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
	for _, c := range cs {
		data := string(c.Data)
		if data == "" {
			data = "null"
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO changes (tbl,id,updated_at,device_id,deleted,data) VALUES (?,?,?,?,?,?)`,
			c.Table, c.ID, c.UpdatedAt, c.DeviceID, c.Deleted, data); err != nil {
			return 0, err
		}
	}
	var seq int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM changes`).Scan(&seq); err != nil {
		return 0, err
	}
	return seq, tx.Commit()
}

// Since returns changes with seq > since in seq order, and the newest seq.
func (s *Store) Since(since int64) ([]Change, int64, error) {
	rows, err := s.db.Query(`SELECT seq,tbl,id,updated_at,device_id,deleted,data FROM changes WHERE seq > ? ORDER BY seq`, since)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out, max := []Change{}, since
	for rows.Next() {
		var c Change
		var seq int64
		var data string
		if err := rows.Scan(&seq, &c.Table, &c.ID, &c.UpdatedAt, &c.DeviceID, &c.Deleted, &data); err != nil {
			return nil, 0, err
		}
		c.Data = json.RawMessage(data)
		out, max = append(out, c), seq
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(out) == 0 { // nothing newer: report the real newest seq
		err = s.db.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM changes`).Scan(&max)
	}
	return out, max, err
}

// Tasks returns the data of each non-deleted task whose change is the newest (updatedAt, then deviceId).
func (s *Store) Tasks() ([]json.RawMessage, error) {
	rows, err := s.db.Query(`
SELECT data FROM changes c WHERE tbl='tasks' AND deleted=0 AND NOT EXISTS (
  SELECT 1 FROM changes d WHERE d.tbl='tasks' AND d.id=c.id AND
   (d.updated_at > c.updated_at OR (d.updated_at = c.updated_at AND d.device_id > c.device_id)))
ORDER BY seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(d))
	}
	return out, rows.Err()
}

// Latest returns the newest change of each id in table, deleted ones included, in seq order. The feed reads with it.
func (s *Store) Latest(tbl string) ([]Change, error) {
	rows, err := s.db.Query(`
SELECT tbl,id,updated_at,device_id,deleted,data FROM changes c WHERE tbl=? AND NOT EXISTS (
  SELECT 1 FROM changes d WHERE d.tbl=c.tbl AND d.id=c.id AND
   (d.updated_at > c.updated_at OR (d.updated_at = c.updated_at AND d.device_id > c.device_id)))
ORDER BY seq`, tbl)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Change{}
	for rows.Next() {
		var c Change
		var data string
		if err := rows.Scan(&c.Table, &c.ID, &c.UpdatedAt, &c.DeviceID, &c.Deleted, &data); err != nil {
			return nil, err
		}
		c.Data = json.RawMessage(data)
		out = append(out, c)
	}
	return out, rows.Err()
}

// Seen reports whether a change with this table and id was written at or after since (epoch milliseconds).
func (s *Store) Seen(tbl, id string, since int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM changes WHERE tbl=? AND id=? AND updated_at>=?)`, tbl, id, since).Scan(&n)
	return n == 1, err
}
