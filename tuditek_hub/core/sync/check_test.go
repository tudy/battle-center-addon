package sync_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
	_ "github.com/tudy/tuditek-hub/modules/boards" // registers the board rules, as cmd/hub does
)

func hub(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	h := httptest.NewServer(sync.Routes(http.NewServeMux(), s, "secret", "", nil, nil))
	t.Cleanup(h.Close)
	return h, s
}

func post(t *testing.T, h *httptest.Server, changes string) (int, string) {
	t.Helper()
	r, err := http.DefaultClient.Do(func() *http.Request {
		req, _ := http.NewRequest("POST", h.URL+"/v1/changes", strings.NewReader(`{"changes":[`+changes+`]}`))
		req.Header.Set("Authorization", "Bearer secret")
		return req
	}())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}

func count(t *testing.T, s *store.Store) int {
	cs, _, err := s.Since(0)
	if err != nil {
		t.Fatal(err)
	}
	return len(cs)
}

const (
	col   = `{"table":"board_columns","id":"c1","updatedAt":1,"deviceId":"p","data":{"boardId":"b1","order":0,"name":"Price","type":"money","currency":"CAD"}}`
	board = `{"table":"boards","id":"b1","updatedAt":1,"deviceId":"p","data":{"name":"Wishlist","slug":"wishlist","kind":"data","view":"table"}}`
)

func row(id, cells string) string {
	return `{"table":"board_rows","id":"` + id + `","updatedAt":1,"deviceId":"p","data":{"boardId":"b1","order":1,"source":"hand","cells":` + cells + `}}`
}

func TestBadMoneyCellIs422AndNothingStored(t *testing.T) {
	h, s := hub(t)
	code, body := post(t, h, board+","+col+","+row("r1", `{"c1":"twelve dollars"}`))
	if code != 422 || !strings.Contains(body, `column "Price": not money`) {
		t.Fatal(code, body)
	}
	if n := count(t, s); n != 0 {
		t.Fatalf("stored %d changes of a refused batch", n)
	}
}

func TestGoodBoardBatchIsStored(t *testing.T) {
	h, s := hub(t)
	if code, body := post(t, h, board+","+col+","+row("r1", `{"c1":"$12.50"}`)); code != 200 {
		t.Fatal(code, body)
	}
	if n := count(t, s); n != 3 {
		t.Fatal(n)
	}
	// a cell checked against the stored column, in a later batch
	if code, body := post(t, h, row("r2", `{"c1":"lots"}`)); code != 422 {
		t.Fatal(code, body)
	}
}

func TestFieldRuleAndBoardStatusRefused(t *testing.T) {
	h, _ := hub(t)
	if code, body := post(t, h, strings.Replace(board, `"view":"table"`, `"view":"grid"`, 1)); code != 422 || !strings.Contains(body, "view must be") {
		t.Fatal(code, body)
	}
	status := `{"table":"board_status","id":"b1","updatedAt":1,"deviceId":"p","data":{"ok":true}}`
	if code, body := post(t, h, status); code != 422 || !strings.Contains(body, "written only by the hub") {
		t.Fatal(code, body)
	}
}

func TestDeletingAColumnDropsItsKeyFromEveryRow(t *testing.T) {
	h, s := hub(t)
	if code, body := post(t, h, board+","+col+","+row("r1", `{"c1":1250}`)+","+row("r2", `{"c1":99}`)); code != 200 {
		t.Fatal(code, body)
	}
	del := `{"table":"board_columns","id":"c1","updatedAt":2,"deviceId":"p","deleted":true,"data":{}}`
	if code, body := post(t, h, del+","+strings.Replace(row("r1", `{"c1":"not money any more","x":1}`), `"updatedAt":1`, `"updatedAt":2`, 1)); code != 200 {
		t.Fatal(code, body)
	}
	rows, err := s.Latest("board_rows")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range rows {
		var r struct{ Cells map[string]any }
		_ = json.Unmarshal(c.Data, &r)
		if _, ok := r.Cells["c1"]; ok {
			t.Fatalf("row %s still has the deleted column: %s", c.ID, c.Data)
		}
	}
	if len(rows) != 2 {
		t.Fatal(len(rows))
	}
}

func TestTableWithNoCheckIsUnchanged(t *testing.T) {
	h, s := hub(t)
	if code, body := post(t, h, `{"table":"tasks","id":"a","updatedAt":1,"deviceId":"p","data":{"title":"anything"}}`); code != 200 {
		t.Fatal(code, body)
	}
	if n := count(t, s); n != 1 {
		t.Fatal(n)
	}
}

func TestACheckNamesItsRule(t *testing.T) {
	sync.Check("lists", func(data json.RawMessage) error {
		if strings.Contains(string(data), "probe") { // the check stays for the other tests, so it minds only this one
			return errors.New("probe rule")
		}
		return nil
	})
	h, s := hub(t)
	code, body := post(t, h, `{"table":"tasks","id":"a","updatedAt":1,"deviceId":"p","data":{}},{"table":"lists","id":"x","updatedAt":1,"deviceId":"p","data":{"probe":1}}`)
	if code != 422 || !strings.Contains(body, "lists x: probe rule") || count(t, s) != 0 {
		t.Fatal(code, body)
	}
}
