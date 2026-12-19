package sync

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
)

func newStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func srv(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	h := httptest.NewServer(Routes(mux, newStore(t), "secret", "", nil, nil))
	t.Cleanup(h.Close)
	return h
}

func do(t *testing.T, method, url, auth, body string) *http.Response {
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Body.Close() })
	return r
}

func TestRejectsWrongToken(t *testing.T) {
	h := srv(t)
	if r := do(t, "GET", h.URL+"/v1/changes?since=0", "Bearer nope", ""); r.StatusCode != 401 {
		t.Fatal(r.StatusCode)
	}
}

func TestRejectsMissingToken(t *testing.T) {
	h := srv(t)
	if r := do(t, "GET", h.URL+"/v1/tasks", "", ""); r.StatusCode != 401 {
		t.Fatal(r.StatusCode)
	}
}

func TestPostThenGet(t *testing.T) {
	h := srv(t)
	body := `{"deviceId":"p","changes":[{"table":"tasks","id":"a","updatedAt":1,"deviceId":"p","deleted":false,"data":{"title":"A","owner":"A"}}]}`
	r := do(t, "POST", h.URL+"/v1/changes", "Bearer secret", body)
	var p struct{ Seq int64 }
	json.NewDecoder(r.Body).Decode(&p)
	if r.StatusCode != 200 || p.Seq != 1 {
		t.Fatal(r.StatusCode, p)
	}
	r = do(t, "GET", h.URL+"/v1/changes?since=0", "Bearer secret", "")
	var g struct {
		Seq     int64
		Changes []store.Change
	}
	json.NewDecoder(r.Body).Decode(&g)
	if g.Seq != 1 || len(g.Changes) != 1 {
		t.Fatal(g)
	}
	r = do(t, "GET", h.URL+"/v1/tasks", "Bearer secret", "")
	var ts []map[string]string
	json.NewDecoder(r.Body).Decode(&ts)
	if len(ts) != 1 || ts[0]["title"] != "A" {
		t.Fatal(ts)
	}
}

func TestAcceptsHomeAssistantSignIn(t *testing.T) {
	calls := 0
	ha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/" || r.Header.Get("Authorization") != "Bearer ha-user" {
			http.Error(w, "no", 401)
			return
		}
		w.Write([]byte(`{"message":"API running."}`))
	}))
	t.Cleanup(ha.Close)
	h := httptest.NewServer(Routes(http.NewServeMux(), newStore(t), "", "http://127.0.0.1:1 "+ha.URL, nil, nil))
	t.Cleanup(h.Close)
	for i := 0; i < 2; i++ {
		if r := do(t, "GET", h.URL+"/v1/tasks", "Bearer ha-user", ""); r.StatusCode != 200 {
			t.Fatal(r.StatusCode)
		}
	}
	if calls != 1 {
		t.Fatalf("HA asked %d times, want 1 (cached)", calls)
	}
	if r := do(t, "GET", h.URL+"/v1/tasks", "Bearer wrong", ""); r.StatusCode != 401 {
		t.Fatal(r.StatusCode)
	}
	if r := do(t, "GET", h.URL+"/v1/tasks", "", ""); r.StatusCode != 401 {
		t.Fatal(r.StatusCode)
	}
}

func TestGetLeavesOutMeta(t *testing.T) {
	h := srv(t)
	body := `{"deviceId":"hub","changes":[{"table":"meta","id":"imported","updatedAt":1,"deviceId":"hub","data":{"count":3}},{"table":"tasks","id":"a","updatedAt":1,"deviceId":"p","data":{"title":"A","owner":"A"}}]}`
	do(t, "POST", h.URL+"/v1/changes", "Bearer secret", body)
	r := do(t, "GET", h.URL+"/v1/changes?since=0", "Bearer secret", "")
	var g struct {
		Seq     int64
		Changes []store.Change
	}
	json.NewDecoder(r.Body).Decode(&g)
	if g.Seq != 2 || len(g.Changes) != 1 || g.Changes[0].Table != "tasks" {
		t.Fatal(g)
	}
}

func TestGetNamesTheHub(t *testing.T) {
	s := newStore(t)
	h := httptest.NewServer(Routes(http.NewServeMux(), s, "secret", "", nil, nil))
	t.Cleanup(h.Close)
	var g struct{ Hub string }
	json.NewDecoder(do(t, "GET", h.URL+"/v1/changes?since=0", "Bearer secret", "").Body).Decode(&g)
	if g.Hub == "" || g.Hub != s.ID() {
		t.Fatal(g.Hub, s.ID())
	}
}
