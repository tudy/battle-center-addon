package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

var today = time.Date(2027, 1, 2, 5, 0, 0, 0, time.UTC)

func ago(days int) int64 { return today.AddDate(0, 0, -days).UnixMilli() }

func row(tbl, id string, days int, data string) Change {
	return Change{Table: tbl, ID: id, UpdatedAt: ago(days), DeviceID: "phone", Data: json.RawMessage(data)}
}

func gone(c Change) Change { c.Deleted = true; return c }

func add(t *testing.T, s *Store, cs ...Change) {
	t.Helper()
	if _, err := s.Add(cs); err != nil {
		t.Fatal(err)
	}
}

func compact(t *testing.T, s *Store) int {
	t.Helper()
	n, err := s.Compact(today)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// slowLatest is what Latest answers, worked out from the log alone.
func slowLatest(t *testing.T, s *Store, tbl string) []Change {
	t.Helper()
	cs, _, err := s.Since(0)
	if err != nil {
		t.Fatal(err)
	}
	last := map[string]int{}
	for i, c := range cs {
		if j, ok := last[c.ID]; c.Table == tbl && (!ok || c.UpdatedAt > cs[j].UpdatedAt || c.UpdatedAt == cs[j].UpdatedAt && c.DeviceID > cs[j].DeviceID) {
			last[c.ID] = i
		}
	}
	out := []Change{}
	for i, c := range cs {
		if j, ok := last[c.ID]; ok && c.Table == tbl && i == j {
			out = append(out, c)
		}
	}
	return out
}

func check(t *testing.T, s *Store, when string, tables ...string) map[string][]Change {
	t.Helper()
	out := map[string][]Change{}
	for _, tbl := range tables {
		got, err := s.Latest(tbl)
		if err != nil {
			t.Fatal(err)
		}
		if want := slowLatest(t, s, tbl); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: Latest(%s) has %d rows and the log says %d, or they differ", when, tbl, len(got), len(want))
		}
		out[tbl] = got
	}
	return out
}

// VF14: three years of edits in any order, by three devices, with removals: the clean-up loses no row that a person made.
func TestCompactNeverLosesARow(t *testing.T) {
	s := newStore(t)
	tables := []string{"tasks", "completions", "runs", "workout_days", "notes", "things", "a_table_of_tomorrow"}
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 6000 {
		c := row(tables[r.IntN(len(tables))], fmt.Sprint("r", r.IntN(300)), r.IntN(1100), fmt.Sprintf(`{"n":%d}`, i))
		c.DeviceID, c.Deleted = []string{"phone", "tablet", "pc"}[r.IntN(3)], r.IntN(10) == 0
		add(t, s, c)
	}
	before := check(t, s, "before", tables...)
	top, _ := s.Newest()
	recent := map[string]bool{}
	all, _, _ := s.Since(0)
	for _, c := range all {
		if c.UpdatedAt >= ago(90) {
			recent[fmt.Sprint(c.Table, c.ID, c.UpdatedAt, c.DeviceID)] = true
		}
	}
	n := compact(t, s)
	if after := check(t, s, "after", tables...); !reflect.DeepEqual(after, before) {
		t.Fatal("the newest rows are not what they were")
	}
	left, seq, _ := s.Since(0)
	if n == 0 || len(left) != len(all)-n || seq != top {
		t.Fatalf("dropped %d of %d, %d left, seq %d was %d", n, len(all), len(left), seq, top)
	}
	for _, c := range left {
		delete(recent, fmt.Sprint(c.Table, c.ID, c.UpdatedAt, c.DeviceID))
	}
	if len(recent) > 0 {
		t.Fatalf("%d versions of the last 90 days are gone", len(recent))
	}
	if n := compact(t, s); n != 0 {
		t.Fatalf("a second clean-up found %d more", n)
	}
}

func TestCompactDropsWhatOnlyTheHubNeeded(t *testing.T) {
	s := newStore(t)
	card := func(lane string) string { return `{"lane":"` + lane + `"}` }
	add(t, s,
		row("source_cards", "pc", 0, `{}`), row("source_cards", "pc", 1, `{}`),
		row("action_key", "new", 6, `null`), row("action_key", "old", 31, `null`),
		row("action_log", "new", 300, `{}`), row("action_log", "old", 366, `{}`),
		row("pc_queue", "new", 80, `{}`), row("pc_queue", "old", 91, `{}`),
		row("inbox_messages", "kept", 200, `{"text":"kept"}`),
		row("inbox_messages", "just", 365, `{"text":"secret"}`), gone(row("inbox_messages", "just", 0, ``)),
		row("inbox_messages", "long", 800, `{"text":"secret"}`), gone(row("inbox_messages", "long", 400, ``)),
		row("feed", "now", 400, card("now")), row("feed", "log", 400, card("log")), row("feed", "newlog", 300, card("log")), row("feed", "odd", 400, `not json`),
		row("feed", "cleared", 500, card("now")), gone(row("feed", "cleared", 400, ``)),
		row("feed", "dealt", 400, card("now")), row("feed_done", "dealt", 399, fmt.Sprintf(`{"version":%d}`, ago(400))),
		row("feed", "again", 390, card("now")), row("feed_done", "again", 395, fmt.Sprintf(`{"version":%d}`, ago(400))),
		gone(row("tasks", "t1", 400, `{"title":"a secret","notes":"more","owner":"p1","shared":true}`)), gone(row("tasks", "t2", 300, `{"title":"stays"}`)),
		gone(row("tasks", "t3", 400, `null`)),
	)
	compact(t, s)
	want := map[string][]string{"source_cards": {}, "action_key": {"new"}, "action_log": {"new"}, "pc_queue": {"new"}, "inbox_messages": {"kept", "just"},
		"feed": {"now", "newlog", "odd", "again"}, "feed_done": {"again"}, "tasks": {"t1", "t2", "t3"}}
	for tbl, ids := range want {
		got := []string{}
		for _, c := range check(t, s, "after", tbl)[tbl] {
			got = append(got, c.ID)
		}
		if !reflect.DeepEqual(got, ids) {
			t.Errorf("%s holds %v, want %v", tbl, got, ids)
		}
	}
	all, _, _ := s.Since(0)
	for _, c := range all {
		if string(c.Data) == `{"text":"secret"}` {
			t.Errorf("what message %s said is still there", c.ID)
		}
	}
	if c, _, _ := s.Current("tasks", "t1"); string(c.Data) != `{"title":"","notes":null,"owner":"p1","shared":true}` || !c.Deleted {
		t.Errorf("t1 is %s", c.Data)
	}
}

// A row stored with a time in 2030 no longer beats what was written after it, and stays the newest where nothing was.
func TestCompactMendsATimeInTheFuture(t *testing.T) {
	s := newStore(t)
	add(t, s, task("a", ago(9), "phone", "first"), task("b", ago(9), "phone", "first"))
	add(t, s, task("a", ago(-900), "tablet", "ahead"), task("b", ago(-900), "tablet", "ahead"), task("b", ago(-901), "tablet", "ahead too"))
	add(t, s, task("a", ago(3), "phone", "after"))
	compact(t, s)
	check(t, s, "after", "tasks")
	for id, want := range map[string]string{"a": "after", "b": "ahead too"} {
		c, _, _ := s.Current("tasks", id)
		if string(c.Data) != `{"title":"`+want+`"}` || c.UpdatedAt > today.UnixMilli() {
			t.Errorf("%s is %s at %d, want %q", id, c.Data, c.UpdatedAt, want)
		}
	}
	if all, _, _ := s.Since(0); len(all) != 6 {
		t.Errorf("%d changes left of 6", len(all))
	}
}

// A store from before this table, and one that an older hub wrote in since, both read right.
func TestAnOlderStoreReadsRight(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sync.db")
	old := func(f func(db *sql.DB)) {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		f(db)
	}
	write := func(db *sql.DB, id string, at int, dev string) {
		if _, err := db.Exec(`INSERT OR IGNORE INTO changes (tbl,id,updated_at,device_id,deleted,data) VALUES ('tasks',?,?,?,0,?)`, id, at, dev, fmt.Sprintf(`{"v":"%d%s"}`, at, dev)); err != nil {
			t.Fatal(err)
		}
	}
	old(func(db *sql.DB) {
		if _, err := db.Exec(`CREATE TABLE changes (seq INTEGER PRIMARY KEY AUTOINCREMENT, tbl TEXT NOT NULL, id TEXT NOT NULL, updated_at INTEGER NOT NULL,
			device_id TEXT NOT NULL, deleted INTEGER NOT NULL, data TEXT NOT NULL, UNIQUE (tbl, id, updated_at, device_id)); CREATE TABLE hub (id TEXT NOT NULL); INSERT INTO hub VALUES ('kept')`); err != nil {
			t.Fatal(err)
		}
		write(db, "a", 5, "x")
		write(db, "a", 7, "a")
		write(db, "a", 7, "z")
		write(db, "a", 6, "x")
		write(db, "b", 1, "x")
	})
	for i := range 2 {
		s, err := OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		got := check(t, s, fmt.Sprint("open ", i), "tasks")["tasks"]
		if s.ID() != "kept" || len(got) != 2 || string(got[i].Data) != []string{`{"v":"7z"}`, `{"v":"8x"}`}[i] {
			t.Fatalf("open %d: %s %v", i, s.ID(), got)
		}
		s.Close()
		old(func(db *sql.DB) { write(db, "a", 8, "x"); write(db, "a", 7, "zz"); write(db, "a", 8, "x") })
	}
}

// The live store takes writes while another connection reads the file, as the nightly copy does.
func TestAWriteDoesNotWaitForAReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sync.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	add(t, s, task("a", 1, "p", "A"), task("b", 1, "p", "B"))
	db, _ := sql.Open("sqlite", path)
	defer db.Close()
	rows, err := db.Query(`SELECT id FROM changes`)
	if err != nil || !rows.Next() {
		t.Fatal(err)
	}
	defer rows.Close()
	began := time.Now()
	add(t, s, task("c", 1, "p", "C"))
	if d := time.Since(began); d > 5*time.Second {
		t.Fatalf("the write waited %v", d)
	}
}
