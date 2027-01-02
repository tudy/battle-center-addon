package tasks

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/store"
)

// hubserver-013: ticking a task whose end action is a lamp that does not answer. The tick is taken at once.
func TestASlowLampDoesNotHoldUpATick(t *testing.T) {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	lamp, asked := make(chan struct{}), make(chan struct{}, 9)
	reg := actions.NewRegistry()
	reg.RegisterHouse("light", func(json.RawMessage) error {
		asked <- struct{}{}
		select {
		case <-lamp:
		case <-time.After(4 * time.Second): // as long as a test may wait
		}
		return nil
	})
	Register(reg, s)
	mux := http.NewServeMux()
	d := actions.Routes(mux, s, reg)
	task := `{"id":"vit","title":"Vitamins","actions":[{"phase":"end","kind":"light","args":{}}]}`
	if _, err := s.Add([]store.Change{{Table: "tasks", ID: "vit", UpdatedAt: 1, DeviceID: "hub", Data: json.RawMessage(task)}}); err != nil {
		t.Fatal(err)
	}
	mux.HandleFunc("POST /v1/changes", func(http.ResponseWriter, *http.Request) {})
	h := Watch(mux, s, d)
	for path, body := range map[string]string{
		"/v1/changes": `{"changes":[{"table":"completions","id":"c1","updatedAt":1,"deviceId":"phone","data":{"taskId":"vit","at":` + strconv.FormatInt(now(), 10) + `}}]}`,
		"/v1/actions": `{"key":"k","kind":"task.complete","device":"phone","issuedAt":` + strconv.FormatInt(now(), 10) + `,"args":{"id":"c2","taskId":"vit"}}`,
	} {
		began := time.Now()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
		if took := time.Since(began); w.Code != 200 || took > 2*time.Second {
			t.Errorf("%s: %d after %v, want an answer in about a second", path, w.Code, took)
		}
	}
	close(lamp)
	for range 2 {
		select {
		case <-asked:
		case <-time.After(5 * time.Second):
			t.Fatal("a lamp was not asked")
		}
	}
	d.Wait()
}
