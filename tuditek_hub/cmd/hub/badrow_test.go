package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/crypt"
	"github.com/tudy/tuditek-hub/core/store"
)

// VF14: one row nobody can read never takes a page down, and the door lets none in.

func testHub(t *testing.T) (*hub, func(method, path, body string) *httptest.ResponseRecorder) {
	t.Helper()
	data, key := t.TempDir(), filepath.Join(t.TempDir(), "hub.key")
	k, _ := crypt.NewKey()
	if err := crypt.SaveKey(key, k); err != nil {
		t.Fatal(err)
	}
	h, err := newHub(t.Context(), cfg{Token: "setup-token", DB: filepath.Join(data, "sync.db"), Devices: filepath.Join(data, "devices.json"),
		People: filepath.Join(data, "people.json"), Backup: t.TempDir(), Key: key})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	id, phone, err := h.devices.Enroll("d")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.people.Enroll("Test person", id); err != nil {
		t.Fatal(err)
	}
	return h, func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+phone)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.handler.ServeHTTP(w, r)
		return w
	}
}

// synced are the tables a device may write (contract/live).
func synced(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("../../contract/live/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct{ Tables []string }
	if err := json.Unmarshal(b, &c); err != nil || len(c.Tables) < 20 {
		t.Fatalf("%d tables, %v", len(c.Tables), err)
	}
	return c.Tables
}

func TestTheDoorRefusesARowNobodyCanRead(t *testing.T) {
	h, call := testHub(t)
	for _, table := range synced(t) {
		for _, junk := range []string{`[1,2]`, `"text"`, `7`, `{"id":{"a":1}}`} {
			if junk == `{"id":{"a":1}}` && (table == "completions" || table == "triggers") {
				continue // their id is the change's own, nobody reads it from the data
			}
			w := call("POST", "/v1/changes", fmt.Sprintf(`{"changes":[{"table":%q,"id":"x","updatedAt":5,"deviceId":"d","data":%s}]}`, table, junk))
			if w.Code != 400 && w.Code != 422 {
				t.Errorf("%s took %s: %d", table, junk, w.Code)
			}
		}
	}
	cs, _, _ := h.live.Since(0)
	for _, c := range cs {
		// From 09:00 the hub writes its own note that the morning's reminders ran; the calls above only ever send the id "x".
		if c.Table == "thing_reminders" && c.ID == "morning" && c.DeviceID == "hub" {
			continue
		}
		t.Errorf("stored all the same: %v", c)
	}
}

func TestOneBadRowNeverTakesAPageDown(t *testing.T) {
	pages := []string{"/v1/routines", "/v1/routines/current", "/v1/things", "/v1/inbox", "/v1/inbox/replies?status=queued", "/v1/share", "/v1/boards", "/v1/cards", "/v1/feed", "/v1/triggers",
		"/v1/search?q=mirror", "/v1/tv/routine", "/v1/changes?since=0", "/v1/tasks", "/v1/mode", "/v1/mode/rules"}
	h, call := testHub(t)
	before := map[string]int{}
	for _, p := range pages {
		before[p] = call("GET", p, "").Code
	}
	tables := append(synced(t), "shares", "notes", "things", "thing_places", "thing_reminders", "inbox_messages", "inbox_replies", "feed_items", "feed_done",
		"mode", "trigger_runs", "pc_queue")
	for i, table := range tables { // as an older hub may have stored it
		for j, junk := range []string{`[1,2]`, `{"id":{"a":1},"routineId":7,"owner":"household","startedAt":"now","days":"all","name":[1],"title":{}}`} {
			if _, err := h.live.Add([]store.Change{{Table: table, ID: fmt.Sprint("bad", i, j), UpdatedAt: time.Now().UnixMilli(), DeviceID: "d", Data: json.RawMessage(junk)}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	good := 0
	for _, p := range pages {
		w := call("GET", p, "")
		if w.Code != before[p] {
			t.Errorf("%s answers %d, before the bad rows %d: %.200s", p, w.Code, before[p], w.Body)
		}
		if before[p] == 200 {
			good++
		}
	}
	if good < len(pages) {
		t.Errorf("only %d pages answered at all: %v", good, before)
	}
	h.daily()
	if b := call("GET", "/v1/health", "").Body.String(); !strings.Contains(b, `"ok":true`) {
		t.Errorf("the night with bad rows: %s", b)
	}
}

// Old history goes on a night whose copy is good, and that copy still holds it.
func TestTheNightCopiesBeforeItCleansUp(t *testing.T) {
	h, _ := testHub(t)
	old := []store.Change{{Table: "tasks", ID: "t", UpdatedAt: 1, DeviceID: "d", Data: json.RawMessage(`{"title":"first"}`)},
		{Table: "tasks", ID: "t", UpdatedAt: 2, DeviceID: "d", Data: json.RawMessage(`{"title":"now"}`)}}
	if _, err := h.live.Add(old); err != nil {
		t.Fatal(err)
	}
	h.daily()
	count := func(s *store.Store) (n int) {
		cs, _, err := s.Since(0)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cs {
			if c.Table == "tasks" {
				n++
			}
		}
		return n
	}
	if n := count(h.live); n != 1 {
		t.Errorf("the hub keeps %d versions, want the one that counts", n)
	}
	back := t.TempDir()
	if restore(h.c.Backup, h.c.Key, back) != 0 {
		t.Fatal("no restore")
	}
	s, err := store.OpenStore(filepath.Join(back, "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n := count(s); n != 2 {
		t.Errorf("the copy holds %d versions, want both", n)
	}
}
