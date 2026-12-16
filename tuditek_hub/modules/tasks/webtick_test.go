package tasks

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/store"
)

// A web tick is task.complete posted to the door. Its task has one end action (a light), which must run once.
func TestWebTickRunsEndActionOnce(t *testing.T) {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	runs := 0
	reg := actions.NewRegistry()
	reg.Register("light", "hub", true, func(json.RawMessage) error { runs++; return nil })
	Register(reg, s)
	mux := http.NewServeMux()
	d := actions.Routes(mux, s, reg)
	task := `{"id":"vit","title":"Vitamins","actions":[{"phase":"end","kind":"light","args":{"light":"bath"}}]}`
	if _, err := s.Add([]store.Change{{Table: "tasks", ID: "vit", UpdatedAt: 1, DeviceID: "hub", Data: json.RawMessage(task)}}); err != nil {
		t.Fatal(err)
	}
	h := Watch(mux, s, d)
	tick := func(key string) {
		body := `{"key":"` + key + `","kind":"task.complete","issuedAt":` + strconv.FormatInt(now(), 10) +
			`,"device":"web","args":{"id":"r9:s1:vit","taskId":"vit"}}`
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/actions", strings.NewReader(body)))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"done"`) {
			t.Fatalf("tick %s: %d %s", key, rec.Code, rec.Body.String())
		}
	}
	tick("w1")
	if runs != 1 {
		t.Fatalf("end action ran %d times after the first web tick, want 1", runs)
	}
	tick("w2") // the same completion id under a new key
	if runs != 1 {
		t.Fatalf("end action ran %d times after a repeat tick, want still 1", runs)
	}
}
