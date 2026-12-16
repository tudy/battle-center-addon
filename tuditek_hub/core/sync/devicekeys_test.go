package sync

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/tudy/tuditek-hub/core/auth"
)

func keysServer(t *testing.T, d *auth.Devices, token string) *httptest.Server {
	t.Helper()
	h := httptest.NewServer(Routes(http.NewServeMux(), newStore(t), token, "", d, nil))
	t.Cleanup(h.Close)
	return h
}

func getStatus(t *testing.T, url, bearer string) int {
	t.Helper()
	req, _ := http.NewRequest("GET", url+"/v1/tasks", nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	return r.StatusCode
}

func TestValidDeviceKeyPasses(t *testing.T) {
	d, _ := auth.Open(filepath.Join(t.TempDir(), "devices.json"))
	_, key, err := d.Enroll("Tablet")
	if err != nil {
		t.Fatal(err)
	}
	if got := getStatus(t, keysServer(t, d, "").URL, key); got != 200 {
		t.Fatalf("valid device key: status %d, want 200", got)
	}
}

func TestRevokedDeviceKeyGets401(t *testing.T) {
	d, _ := auth.Open(filepath.Join(t.TempDir(), "devices.json"))
	id, key, _ := d.Enroll("Phone")
	if err := d.Revoke(id); err != nil {
		t.Fatal(err)
	}
	if got := getStatus(t, keysServer(t, d, "").URL, key); got != 401 {
		t.Fatalf("revoked device key: status %d, want 401", got)
	}
}

func TestSharedTokenGets401WhenSwitchedOff(t *testing.T) {
	d, _ := auth.Open(filepath.Join(t.TempDir(), "devices.json"))
	srv := keysServer(t, d, "shared")
	if got := getStatus(t, srv.URL, "shared"); got != 200 {
		t.Fatalf("shared token while on: status %d, want 200", got)
	}
	if err := d.SetSharedToken(false); err != nil {
		t.Fatal(err)
	}
	if got := getStatus(t, srv.URL, "shared"); got != 401 {
		t.Fatalf("shared token while off: status %d, want 401", got)
	}
}

func TestReadOnlyKeyOpensOnlyRoutinesGet(t *testing.T) {
	d, _ := auth.Open(filepath.Join(t.TempDir(), "devices.json"))
	_, key, err := d.EnrollReadOnly("house")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {}) // every route answers 200 once past the guard
	srv := httptest.NewServer(Routes(mux, newStore(t), "", "", d, nil))
	t.Cleanup(srv.Close)
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/v1/routines", 200},
		{"GET", "/v1/routines/current", 200},
		{"POST", "/v1/routines/r1/plan", 403},
		{"GET", "/v1/tasks", 403},
		{"GET", "/v1/devices", 403},
		{"DELETE", "/v1/devices/x", 403},
		{"POST", "/v1/changes", 403},
		{"GET", "/v1/routines/../tasks", 403},
	} {
		req, _ := http.NewRequest(c.method, srv.URL+c.path, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != c.want {
			t.Errorf("%s %s: status %d, want %d", c.method, c.path, r.StatusCode, c.want)
		}
	}
}
