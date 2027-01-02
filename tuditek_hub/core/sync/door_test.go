package sync

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
)

// One test per table and per kind of device (row VF7). Any table of the hub that is not in ours must be refused, so a
// new module's private table belongs in private below.
var (
	ours = []string{"tasks", "completions", "excuses", "pauses", "lists", "prefs", "routines", "steps", "schedules", "routine_starts", "runs", "step_runs",
		"workout_days", "exercises", "workouts", "sets", "workout_plans", "boards", "board_columns", "board_rows", "triggers"}
	private = []string{"inbox_messages", "inbox_replies", "inbox_people", "inbox_reads", "feed", "feed_done", "meta", "mode", "action_key", "action_log", "shares", "notes", "trigger_runs", "board_status",
		"pc_queue", "source_cards", "things", "thing_places", "thing_reminders", "a_table_nobody_knows", "", "Tasks", "tasks "}
)

// boards have rules of their own (modules/boards); every other table takes any object here.
var goodData = map[string]string{
	"boards":        `{"name":"Wishlist","slug":"wishlist","kind":"data","view":"table"}`,
	"board_columns": `{"boardId":"b1","order":0,"name":"Price","type":"money","currency":"CAD"}`,
	"board_rows":    `{"boardId":"b1","order":1,"source":"hand","cells":{}}`,
}

func TestEveryTableAndKindOfDevice(t *testing.T) {
	d, err := auth.Open(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := people.Open(filepath.Join(t.TempDir(), "people.json"))
	if err != nil {
		t.Fatal(err)
	}
	key := func(name string) (string, string) {
		id, k, err := d.Enroll(name)
		if err != nil {
			t.Fatal(err)
		}
		return id, k
	}
	phoneID, phone := key("phone")
	_, tv := key("tv")
	_, tablet := key("tablet")
	_, pc := key("pc")
	_, display, err := d.EnrollReadOnly("display")
	if err != nil {
		t.Fatal(err)
	}
	s := newStore(t)
	h := httptest.NewServer(Routes(http.NewServeMux(), s, "setup", fakeHA(t).URL, d, dir))
	t.Cleanup(h.Close)
	put := func(k, table string) int {
		data := json.RawMessage(goodData[table])
		if len(data) == 0 {
			data = json.RawMessage(`{"v":1}`)
		}
		row, _ := json.Marshal(map[string]any{"changes": []map[string]any{{"table": table, "id": "x-" + k, "updatedAt": 5, "deviceId": "p", "data": data}}})
		return do(t, "POST", h.URL+"/v1/changes", "Bearer "+k, string(row)).StatusCode
	}
	stored := func() int { return len(all(t, s)) }

	// Before anyone is in the home, a device is the owner's own.
	for _, tbl := range ours {
		if c := put(pc, tbl); c != 200 {
			t.Errorf("an unlinked device in a home with no people, %s: %d", tbl, c)
		}
	}
	if _, err := dir.Enroll("Test person", phoneID); err != nil {
		t.Fatal(err)
	}
	for _, who := range []struct {
		kind, key string
		house     bool
	}{{"the person's phone", phone, false}, {"the setup token", "setup", false}, {"Home Assistant's owner", "ha-owner", false},
		{"the TV", tv, true}, {"the wall tablet", tablet, true}, {"the PC, not linked yet", pc, true}} {
		for _, tbl := range ours {
			want := 200
			if who.house && tbl == "triggers" {
				want = 422
			}
			if c := put(who.key, tbl); c != want {
				t.Errorf("%s writes %s: %d, want %d", who.kind, tbl, c, want)
			}
		}
		before := stored()
		for _, tbl := range private {
			if c := put(who.key, tbl); c != 403 && c != 422 {
				t.Errorf("%s writes the hub's %q: %d", who.kind, tbl, c)
			}
		}
		if stored() != before {
			t.Errorf("%s left a row in a private table", who.kind)
		}
	}
	before := stored()
	for _, who := range []struct {
		kind, key string
		want      int
	}{{"a read-only display", display, 403}, {"a Home Assistant guest", "ha-guest", 401}, {"nobody", "stranger", 401}} {
		for _, tbl := range append(append([]string{}, ours...), private...) {
			if c := put(who.key, tbl); c != who.want {
				t.Errorf("%s writes %q: %d, want %d", who.kind, tbl, c, who.want)
			}
		}
	}
	if stored() != before {
		t.Error("a refused caller left a row")
	}
}

func all(t *testing.T, s *store.Store) []store.Change {
	t.Helper()
	cs, _, err := s.Since(0)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// A good row beside a private one is not stored either: a batch is all or nothing.
func TestOnePrivateRowRefusesTheBatch(t *testing.T) {
	s := newStore(t)
	h := httptest.NewServer(Routes(http.NewServeMux(), s, "secret", "", nil, nil))
	t.Cleanup(h.Close)
	r := do(t, "POST", h.URL+"/v1/changes", "Bearer secret", `{"changes":[`+change("tasks", 1, "a")+`,`+change("inbox_replies", 1, "a")+`]}`)
	if r.StatusCode != 422 || len(all(t, s)) != 0 {
		t.Fatal(r.StatusCode, all(t, s))
	}
}

func change(table string, at int64, title string) string {
	return fmt.Sprintf(`{"table":%q,"id":"t1","updatedAt":%d,"deviceId":"p","data":{"title":%q}}`, table, at, title)
}

// syncHub is a hub at a fixed time, and how to post rows, move its clock and read a task's title.
func syncHub(t *testing.T) (post func(rows ...string) (int, int64), move func(time.Duration), title func() string, s *store.Store, at int64) {
	t.Helper()
	start := time.UnixMilli(1_800_000_000_000)
	move = clock(t, start)
	s = newStore(t)
	h := httptest.NewServer(Routes(http.NewServeMux(), s, "secret", "", nil, nil))
	t.Cleanup(h.Close)
	post = func(rows ...string) (int, int64) {
		r := do(t, "POST", h.URL+"/v1/changes", "Bearer secret", `{"changes":[`+strings.Join(rows, ",")+`]}`)
		var a struct{ Now int64 }
		json.NewDecoder(r.Body).Decode(&a)
		return r.StatusCode, a.Now
	}
	title = func() string {
		var ts []struct{ Title string }
		json.NewDecoder(do(t, "GET", h.URL+"/v1/tasks", "Bearer secret", "").Body).Decode(&ts)
		if len(ts) != 1 {
			t.Fatalf("%d tasks", len(ts))
		}
		return ts[0].Title
	}
	return post, move, title, s, start.UnixMilli()
}

// 005: a phone a year ahead edits a task; a second later the PC's edit must win.
func TestAClockAheadDoesNotWinForever(t *testing.T) {
	post, move, title, _, at := syncHub(t)
	if c, n := post(change("tasks", at+365*24*3600_000, "from the wrong clock")); c != 200 || n != at {
		t.Fatal(c, n)
	}
	if title() != "from the wrong clock" {
		t.Fatal("the edit was lost:", title())
	}
	move(time.Second)
	if c, _ := post(change("tasks", at+1000, "from the right clock")); c != 200 || title() != "from the right clock" {
		t.Fatal(c, title())
	}
}

func TestAClockALittleAheadIsKept(t *testing.T) {
	post, _, _, s, at := syncHub(t)
	post(change("tasks", at+60_000, "a"))
	if cs := all(t, s); len(cs) != 1 || cs[0].UpdatedAt != at+60_000 {
		t.Fatal(cs)
	}
}

func TestATimeBefore1970IsRefused(t *testing.T) {
	post, _, _, s, _ := syncHub(t)
	if c, _ := post(change("tasks", -1, "a")); c != 400 || len(all(t, s)) != 0 {
		t.Fatal(c)
	}
}

// The answers carry the hub's time, so an app can see its own clock is wrong.
func TestAnswersCarryTheHubsTime(t *testing.T) {
	at := time.UnixMilli(1_800_000_000_000)
	clock(t, at)
	h := srv(t)
	var g struct{ Now int64 }
	json.NewDecoder(do(t, "GET", h.URL+"/v1/changes?since=0", "Bearer secret", "").Body).Decode(&g)
	if g.Now != at.UnixMilli() {
		t.Fatal(g.Now)
	}
}

// 018: a tick and its note in the same millisecond. Both are kept and the later one counts.
func TestTwoChangesInOneMillisecondAreBothKept(t *testing.T) {
	t.Run("in one batch", func(t *testing.T) {
		post, _, title, s, at := syncHub(t)
		if c, _ := post(change("tasks", at, "one"), change("tasks", at, "two"), change("tasks", at, "three")); c != 200 || title() != "three" || len(all(t, s)) != 3 {
			t.Fatal(c, title(), all(t, s))
		}
	})
	t.Run("in two", func(t *testing.T) {
		post, _, title, s, at := syncHub(t)
		post(change("tasks", at, "one"))
		if c, _ := post(change("tasks", at, "two")); c != 200 || title() != "two" || len(all(t, s)) != 2 {
			t.Fatal(c, title(), all(t, s))
		}
	})
	t.Run("old stamps in one batch", func(t *testing.T) {
		post, _, title, _, at := syncHub(t)
		if post(change("tasks", at-3600_000, "one"), change("tasks", at-3600_000, "two")); title() != "two" {
			t.Fatal(title())
		}
	})
}

// A phone that did not hear the answer sends the same rows again: nothing doubles and nothing old comes back.
func TestSendingAgainChangesNothing(t *testing.T) {
	post, move, title, s, at := syncHub(t)
	batch := []string{change("tasks", at, "one"), change("tasks", at, "two")}
	post(batch...)
	post(batch[1])
	if n := len(all(t, s)); n != 2 || title() != "two" {
		t.Fatal(n, title())
	}
	move(time.Hour)
	post(change("tasks", at, "an older copy of the row")) // what the app sends after it meets a new hub
	if n := len(all(t, s)); n != 2 || title() != "two" {
		t.Fatal(n, title(), all(t, s))
	}
}
