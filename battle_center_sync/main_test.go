package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func srv(t *testing.T) *httptest.Server {
	h := httptest.NewServer(Handler(newStore(t), "secret"))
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
	body := `{"deviceId":"p","changes":[{"table":"tasks","id":"a","updatedAt":1,"deviceId":"p","deleted":false,"data":{"title":"A"}}]}`
	r := do(t, "POST", h.URL+"/v1/changes", "Bearer secret", body)
	var p struct{ Seq int64 }
	json.NewDecoder(r.Body).Decode(&p)
	if r.StatusCode != 200 || p.Seq != 1 {
		t.Fatal(r.StatusCode, p)
	}
	r = do(t, "GET", h.URL+"/v1/changes?since=0", "Bearer secret", "")
	var g struct {
		Seq     int64
		Changes []Change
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
