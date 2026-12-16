package actions

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
	hubsync "github.com/tudy/tuditek-hub/core/sync"
)

const token = "secret"

var t0 = time.UnixMilli(1_800_000_000_000)

// setup serves the door behind the sync guard on 127.0.0.1, as cmd/hub does.
func setup(t *testing.T, reg *Registry) (string, *Door, *store.Store) {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	mux := http.NewServeMux()
	d := Routes(mux, s, reg)
	d.now = func() time.Time { return t0 }
	srv := httptest.NewServer(hubsync.Routes(mux, s, token, "", nil, nil))
	t.Cleanup(srv.Close)
	return srv.URL, d, s
}

func post(t *testing.T, url, auth, body string) (int, result) {
	t.Helper()
	req, _ := http.NewRequest("POST", url+"/v1/actions", strings.NewReader(body))
	req.Header.Set("Authorization", auth)
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var res result
	if r.StatusCode == 200 {
		json.NewDecoder(r.Body).Decode(&res)
	}
	return r.StatusCode, res
}

func body(key, kind string, issuedAt int64) string {
	b, _ := json.Marshal(request{Key: key, Kind: kind, IssuedAt: issuedAt, Device: "phone", Args: json.RawMessage(`{"light":"bath"}`)})
	return string(b)
}

func registry(runs *int) *Registry {
	reg := NewRegistry()
	reg.Register("light", "hub", true, func(json.RawMessage) error { *runs++; return nil })
	reg.Register("vacuum", "hub", false, func(json.RawMessage) error { *runs++; return nil })
	reg.Register("cast", "device", true, func(json.RawMessage) error { *runs++; return nil })
	reg.Register("broken", "hub", true, func(json.RawMessage) error { return io.ErrUnexpectedEOF })
	return reg
}

func TestDoneThenDuplicate(t *testing.T) {
	runs := 0
	url, _, _ := setup(t, registry(&runs))
	ms := t0.UnixMilli()
	if code, res := post(t, url, "Bearer "+token, body("k1", "light", ms)); code != 200 || res.Status != "done" {
		t.Fatalf("first: %d %+v", code, res)
	}
	if _, res := post(t, url, "Bearer "+token, body("k1", "light", ms)); res.Status != "duplicate" {
		t.Fatalf("second: %+v", res)
	}
	if runs != 1 {
		t.Fatalf("ran %d times, want 1", runs)
	}
}

func TestStaleBoundary(t *testing.T) {
	runs := 0
	url, _, _ := setup(t, registry(&runs))
	ms := t0.UnixMilli()
	if _, res := post(t, url, "Bearer "+token, body("old", "light", ms-121_000)); res.Status != "stale" {
		t.Fatalf("121 s old: %+v", res)
	}
	if _, res := post(t, url, "Bearer "+token, body("edge", "light", ms-120_000)); res.Status != "done" {
		t.Fatalf("120 s old should still run: %+v", res)
	}
	if runs != 1 {
		t.Fatalf("stale ran: runs=%d", runs)
	}
}

func TestRefusals(t *testing.T) {
	runs := 0
	url, _, _ := setup(t, registry(&runs))
	ms := t0.UnixMilli()
	cases := map[string]string{
		"unknown kind": body("a", "nope", ms),
		"desk only":    body("b", "vacuum", ms),
		"device kind":  body("c", "cast", ms),
		"run fails":    body("d", "broken", ms),
	}
	for name, b := range cases {
		if _, res := post(t, url, "Bearer "+token, b); res.Status != "refused" {
			t.Errorf("%s: %+v", name, res)
		}
	}
	if runs != 0 {
		t.Fatalf("refused kinds ran: %d", runs)
	}
}

func TestKeyExpiresAfterSevenDays(t *testing.T) {
	runs := 0
	url, d, _ := setup(t, registry(&runs))
	ms := t0.UnixMilli()
	post(t, url, "Bearer "+token, body("k", "light", ms))
	d.now = func() time.Time { return t0.Add(8 * 24 * time.Hour) }
	later := t0.Add(8 * 24 * time.Hour).UnixMilli()
	if _, res := post(t, url, "Bearer "+token, body("k", "light", later)); res.Status != "done" {
		t.Fatalf("after 8 days: %+v", res)
	}
}

func TestEveryResultIsLogged(t *testing.T) {
	runs := 0
	url, _, s := setup(t, registry(&runs))
	ms := t0.UnixMilli()
	post(t, url, "Bearer "+token, body("x", "light", ms))
	post(t, url, "Bearer "+token, body("x", "light", ms))
	post(t, url, "Bearer "+token, body("y", "nope", ms))
	cs, _, err := s.Since(0)
	if err != nil {
		t.Fatal(err)
	}
	var logged []string
	for _, c := range cs {
		if c.Table == logTable {
			var e struct{ Status string }
			json.Unmarshal(c.Data, &e)
			logged = append(logged, e.Status)
		}
	}
	if strings.Join(logged, ",") != "done,duplicate,refused" {
		t.Fatalf("log = %v", logged)
	}
}

func TestCatalogAndAuthAndBadInput(t *testing.T) {
	runs := 0
	url, _, _ := setup(t, registry(&runs))
	ms := t0.UnixMilli()
	if code, _ := post(t, url, "Bearer nope", body("z", "light", ms)); code != 401 {
		t.Fatalf("bad token: %d", code)
	}
	if code, _ := post(t, url, "Bearer "+token, `{"kind":"light"}`); code != 400 {
		t.Fatalf("no key: %d", code)
	}
	if code, _ := post(t, url, "Bearer "+token, `not json`); code != 400 {
		t.Fatalf("bad json: %d", code)
	}
	req, _ := http.NewRequest("GET", url+"/v1/actions/catalog", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	buf.ReadFrom(r.Body)
	r.Body.Close()
	if !strings.Contains(buf.String(), `"kinds":["broken","cast","light","vacuum"]`) {
		t.Fatalf("catalog = %s", buf.String())
	}
}
