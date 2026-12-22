package boards

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
)

// newHub is the boards calls on a fresh store; no window, no network.
func newHub(t *testing.T) (*http.ServeMux, *store.Store) {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	mux := http.NewServeMux()
	Routes(mux, s, nil, nil, nil)
	return mux, s
}

func call(t *testing.T, mux http.Handler, method, url, body string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, url, strings.NewReader(body)))
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestTemplateGivesItsColumns(t *testing.T) {
	mux, _ := newHub(t)
	code, out := call(t, mux, "POST", "/v1/boards", `{"name":"Gifts","template":"wishlist"}`)
	if code != 200 {
		t.Fatalf("status %d: %v", code, out)
	}
	var names []string
	for _, c := range out["columns"].([]any) {
		names = append(names, c.(map[string]any)["name"].(string))
	}
	if got := strings.Join(names, ","); got != "Name,Price,Shop,Link,Got" {
		t.Fatalf("wishlist columns = %s", got)
	}
}

func TestBoardNameIsCheckedAndSlugIsUnique(t *testing.T) {
	mux, _ := newHub(t)
	if code, _ := call(t, mux, "POST", "/v1/boards", `{"name":"  ","template":"blank"}`); code != 422 {
		t.Fatalf("empty name: status %d, want 422", code)
	}
	_, a := call(t, mux, "POST", "/v1/boards", `{"name":"Café"}`)
	_, b := call(t, mux, "POST", "/v1/boards", `{"name":"Cafe"}`)
	sa := a["board"].(map[string]any)["slug"]
	sb := b["board"].(map[string]any)["slug"]
	if sa != "cafe" || sb != "cafe-2" {
		t.Fatalf("slugs = %v, %v; want cafe, cafe-2", sa, sb)
	}
}

func TestPasteSaysWhatItWouldBecomeAndSavesNothing(t *testing.T) {
	mux, s := newHub(t)
	code, out := call(t, mux, "POST", "/v1/boards/paste", `{"text":"Name,Price\nTea,$4.50\nMilk,$3"}`)
	if code != 200 {
		t.Fatalf("status %d: %v", code, out)
	}
	if rows := out["rows"].([]any); len(rows) != 2 {
		t.Fatalf("paste rows = %d, want 2", len(rows))
	}
	if cs, _ := s.Latest("boards"); len(cs) != 0 {
		t.Fatalf("paste saved %d boards, want none", len(cs))
	}
}

func TestFromPasteSkipsABadMoneyCell(t *testing.T) {
	mux, _ := newHub(t)
	body := `{"name":"Spend","columns":[{"name":"Item","type":"text"},{"name":"Price","type":"money"}],
	 "rows":[["Tea","$4.50"],["Milk","lots"]]}`
	code, out := call(t, mux, "POST", "/v1/boards/from-paste", body)
	if code != 200 {
		t.Fatalf("status %d: %v", code, out)
	}
	if out["added"] != 2.0 || out["skipped"] != 1.0 {
		t.Fatalf("added=%v skipped=%v, want 2 and 1", out["added"], out["skipped"])
	}
}

func TestBadMoneyCellFailsValidation(t *testing.T) {
	cols := []Column{{ID: "p", Name: "Price", Type: "money", Currency: "CAD"}}
	if err := ValidateCells(cols, map[string]any{"p": "lots"}); err == nil {
		t.Fatal("a money cell with no number passed validation")
	}
	if err := ValidateCells(cols, map[string]any{"p": 129999}); err != nil {
		t.Fatalf("a good money cell failed: %v", err)
	}
}

func TestPrivateBoardIsNotSeenByAnotherPerson(t *testing.T) {
	_, s := newHub(t)
	priv := boardRec{ID: "b1", Name: "Mine", Slug: "mine", Kind: "data", View: "table", Owner: "p1"}
	c, err := change("boards", "b1", priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add([]store.Change{c}); err != nil {
		t.Fatal(err)
	}
	sn, err := read(s, sync.Viewer{Person: "p2"})
	if err != nil || len(sn.boards) != 0 {
		t.Fatalf("p2 sees %d boards (err %v), want none", len(sn.boards), err)
	}
	sn, err = read(s, sync.Viewer{Person: "p1"})
	if err != nil || len(sn.boards) != 1 {
		t.Fatalf("p1 sees %d boards (err %v), want its own one", len(sn.boards), err)
	}
}

// listUpdatedAt is updatedAt of each board in the list answer, by board id.
func listUpdatedAt(t *testing.T, mux http.Handler) map[string]int64 {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/boards", nil))
	var list []struct {
		Board     boardRec `json:"board"`
		UpdatedAt int64    `json:"updatedAt"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	out := map[string]int64{}
	for _, x := range list {
		out[x.Board.ID] = x.UpdatedAt
	}
	return out
}

func TestListSaysWhenADataBoardLastChanged(t *testing.T) {
	mux, s := newHub(t)
	add := func(tbl, id string, at int64, deleted bool, data string) {
		t.Helper()
		if _, err := s.Add([]store.Change{{Table: tbl, ID: id, UpdatedAt: at, DeviceID: "t", Deleted: deleted,
			Data: json.RawMessage(data)}}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(step string, a, b int64) {
		t.Helper()
		if got := listUpdatedAt(t, mux); got["a"] != a || got["b"] != b {
			t.Fatalf("%s: updatedAt = %v, want a=%d b=%d", step, got, a, b)
		}
	}
	add("boards", "a", 100, false, `{"id":"a","name":"A","slug":"a","kind":"data","owner":"household"}`)
	add("boards", "b", 150, false, `{"id":"b","name":"B","slug":"b","kind":"data","owner":"household"}`)
	want("new boards", 100, 150)
	add("board_rows", "r1", 200, false, `{"id":"r1","boardId":"a","cells":{},"owner":"household"}`)
	add("board_rows", "r2", 180, false, `{"id":"r2","boardId":"a","cells":{},"owner":"household"}`)
	want("rows added", 200, 150)
	add("board_columns", "c1", 250, false, `{"id":"c1","boardId":"a","name":"X","type":"text","owner":"household"}`)
	want("column added", 250, 150)
	add("board_rows", "r1", 300, true, `{"id":"r1","boardId":"a","cells":{},"owner":"household"}`)
	want("row deleted", 300, 150)
	add("boards", "a", 400, false, `{"id":"a","name":"A2","slug":"a","kind":"data","owner":"household"}`)
	want("renamed", 400, 150)
}

func TestListGivesAPageBoardItsPageFilesDate(t *testing.T) {
	mux, s := newHub(t)
	dir := t.TempDir()
	t.Setenv("HUB_PAGES_DIR", dir)
	if _, err := s.Add([]store.Change{{Table: "boards", ID: "p", UpdatedAt: 100, DeviceID: "t",
		Data: json.RawMessage(`{"id":"p","name":"P","slug":"wishlist-page","kind":"page","owner":"household"}`)}}); err != nil {
		t.Fatal(err)
	}
	if got := listUpdatedAt(t, mux)["p"]; got != 100 {
		t.Fatalf("a page with no file date: updatedAt = %d, want the board's change 100", got)
	}
	file := filepath.Join(dir, "wishlist-page", "page.html")
	saved := time.UnixMilli(1_700_000_000_000)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, saved, saved); err != nil {
		t.Fatal(err)
	}
	if got := listUpdatedAt(t, mux)["p"]; got != saved.UnixMilli() {
		t.Fatalf("updatedAt = %d, want the page file's date %d", got, saved.UnixMilli())
	}
}
