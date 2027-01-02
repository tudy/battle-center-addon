package search

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
)

// TestSearchEndToEnd writes tasks to a real store, then asks GET /v1/search for them.
func TestSearchEndToEnd(t *testing.T) {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Add([]store.Change{
		{Table: "tasks", ID: "t1", UpdatedAt: 10, DeviceID: "hub", Data: json.RawMessage(`{"title":"Pay rent","owner":"tudy","shared":true}`)},
		{Table: "tasks", ID: "t2", UpdatedAt: 20, DeviceID: "hub", Data: json.RawMessage(`{"title":"Pay the rent late","owner":"sam"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	ix := New(s, nil, CoreSources()...)
	mux := http.NewServeMux()
	Routes(mux, ix, func(*http.Request) Viewer { return Viewer{Viewer: "tudy"} })

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/search?q=rent", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Groups []struct {
			Group string `json:"group"`
			Total int    `json:"total"`
			Items []struct {
				ID    string `json:"id"`
				Title string `json:"title"`
				Open  string `json:"open"`
			} `json:"items"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Groups) != 1 || got.Groups[0].Group != "tasks" || got.Groups[0].Total != 1 {
		t.Fatalf("want one tasks group with one match (sam's private task hidden), got %+v", got.Groups)
	}
	if it := got.Groups[0].Items[0]; it.ID != "t1" || it.Open != "/tasks/t1" {
		t.Fatalf("want t1 opening /tasks/t1, got %+v", it)
	}
}

// The routine that Liftz runs by itself is stored, and never found.
func TestSearchLeavesOutTheRoutineOfLiftz(t *testing.T) {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Add([]store.Change{
		{Table: "routines", ID: "liftz", UpdatedAt: 10, DeviceID: "phone", Data: json.RawMessage(`{"name":"Liftz","shared":true}`)},
		{Table: "routines", ID: "r", UpdatedAt: 10, DeviceID: "phone", Data: json.RawMessage(`{"name":"Morning","shared":true}`)},
	}); err != nil {
		t.Fatal(err)
	}
	ds, err := routines().Load(s, nil)
	if err != nil || len(ds) != 1 || ds[0].ID != "r" {
		t.Fatalf("%+v %v", ds, err)
	}
}
