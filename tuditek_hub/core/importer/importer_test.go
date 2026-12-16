package importer

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
)

const oldFeed = `{"seq":5,"changes":[` +
	`{"table":"tasks","id":"t1","updatedAt":100,"deviceId":"phone","deleted":false,"data":{"title":"Milk"}},` +
	`{"table":"tasks","id":"t2","updatedAt":110,"deviceId":"phone","deleted":false,"data":{"title":"Bins"}},` +
	`{"table":"tasks","id":"t3","updatedAt":120,"deviceId":"tab","deleted":true,"data":null},` +
	`{"table":"completions","id":"c1","updatedAt":130,"deviceId":"phone","deleted":false,"data":{"taskId":"t1"}},` +
	`{"table":"completions","id":"c2","updatedAt":140,"deviceId":"tab","deleted":false,"data":{"taskId":"t2"}}` +
	`]}`

func newStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// oldAddOn serves oldFeed on 127.0.0.1 and counts requests; it only ever answers GET.
func oldAddOn(t *testing.T, status int, body string, hits *int) string {
	t.Helper()
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits++
		if r.Method != "GET" || r.URL.Path != "/v1/changes" || r.URL.Query().Get("since") != "0" ||
			r.Header.Get("Authorization") != "Bearer old-token" {
			http.Error(w, "unexpected request", 400)
			return
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(h.Close)
	return h.URL
}

func TestImportsEveryChangeIdentical(t *testing.T) {
	hits := 0
	url := oldAddOn(t, 200, oldFeed, &hits)
	s := newStore(t)
	n, err := Run(s, url, "old-token")
	if err != nil || n != 5 {
		t.Fatalf("Run = %d, %v; want 5, nil", n, err)
	}
	got, _, err := s.Since(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 || got[5].Table != "meta" || got[5].ID != "imported" || string(got[5].Data) != `{"count":5}` {
		t.Fatalf("store holds %d changes, last %+v", len(got), got[len(got)-1])
	}
	want := []string{
		`tasks|t1|100|phone|false|{"title":"Milk"}`,
		`tasks|t2|110|phone|false|{"title":"Bins"}`,
		`tasks|t3|120|tab|true|null`,
		`completions|c1|130|phone|false|{"taskId":"t1"}`,
		`completions|c2|140|tab|false|{"taskId":"t2"}`,
	}
	for i, c := range got[:5] {
		have := fmt.Sprintf("%s|%s|%d|%s|%t|%s", c.Table, c.ID, c.UpdatedAt, c.DeviceID, c.Deleted, c.Data)
		if have != want[i] {
			t.Errorf("change %d = %s; want %s", i, have, want[i])
		}
	}
	tasks, err := s.Tasks()
	if err != nil || len(tasks) != 2 {
		t.Fatalf("Tasks = %d, %v; want 2 live tasks", len(tasks), err)
	}
}

func TestRunsOnce(t *testing.T) {
	hits := 0
	url := oldAddOn(t, 200, oldFeed, &hits)
	s := newStore(t)
	if _, err := Run(s, url, "old-token"); err != nil {
		t.Fatal(err)
	}
	n, err := Run(s, url, "old-token")
	if err != nil || n != 0 || hits != 1 {
		t.Fatalf("second Run = %d, %v after %d requests; want 0, nil after 1", n, err, hits)
	}
}

func TestFailureWritesNothingAndRetries(t *testing.T) {
	hits := 0
	bad := oldAddOn(t, 500, "boom", &hits)
	s := newStore(t)
	if n, err := Run(s, bad, "old-token"); err == nil || n != 0 {
		t.Fatalf("Run on 500 = %d, %v; want an error", n, err)
	}
	if cs, _, _ := s.Since(0); len(cs) != 0 {
		t.Fatalf("store holds %d changes after a failed import", len(cs))
	}
	good := oldAddOn(t, 200, oldFeed, &hits)
	if n, err := Run(s, good, "old-token"); err != nil || n != 5 {
		t.Fatalf("retry Run = %d, %v; want 5, nil", n, err)
	}
}

func TestBadJSONWritesNothing(t *testing.T) {
	hits := 0
	url := oldAddOn(t, 200, `{"changes":[{"table":"tasks"`, &hits)
	s := newStore(t)
	if _, err := Run(s, url, "old-token"); err == nil {
		t.Fatal("truncated JSON must be an error")
	}
	if cs, _, _ := s.Since(0); len(cs) != 0 {
		t.Fatalf("store holds %d changes after bad JSON", len(cs))
	}
}

func TestNoURLDoesNothing(t *testing.T) {
	s := newStore(t)
	if n, err := Run(s, "", ""); n != 0 || err != nil {
		t.Fatalf("Run with no URL = %d, %v", n, err)
	}
}
