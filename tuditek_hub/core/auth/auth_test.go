package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const setup = "setup-test-token"

func newHub(t *testing.T) (*Devices, *http.ServeMux, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "devices.json")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Routes(mux, d, setup, nil)
	return d, mux, path
}

func do(mux http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func enroll(t *testing.T, mux http.Handler, name string) (id, key string) {
	t.Helper()
	w := do(mux, "POST", "/v1/devices", setup, `{"name":"`+name+`"}`)
	if w.Code != 201 {
		t.Fatalf("enroll %s: got %d %s", name, w.Code, w.Body)
	}
	var got struct{ ID, Key string }
	json.Unmarshal(w.Body.Bytes(), &got)
	return got.ID, got.Key
}

func TestEnrollGivesKeyThatChecks(t *testing.T) {
	d, mux, _ := newHub(t)
	id, key := enroll(t, mux, "phone")
	if !d.Check(key) {
		t.Fatal("new key should check")
	}
	if d.Check(key+"x") || d.Check("") {
		t.Fatal("wrong or empty key must not check")
	}
	if id == "" || len(key) < 32 {
		t.Fatalf("id or key too short: %q %q", id, key)
	}
}

func TestKeysStoredHashed(t *testing.T) {
	_, mux, path := newHub(t)
	_, key := enroll(t, mux, "tab")
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), key) {
		t.Fatal("the device file must not contain the key in clear")
	}
}

func TestRevokeStopsKeyAndKeepsRecord(t *testing.T) {
	d, mux, _ := newHub(t)
	id, key := enroll(t, mux, "old-phone")
	if w := do(mux, "DELETE", "/v1/devices/"+id, key, ""); w.Code != 204 {
		t.Fatalf("revoke by own key: got %d", w.Code)
	}
	if d.Check(key) {
		t.Fatal("revoked key must not check")
	}
	list := d.List()
	if len(list) != 1 || !list[0].Revoked {
		t.Fatalf("record should stay, marked revoked: %+v", list)
	}
}

func TestRevokedKeyCannotCallRoutes(t *testing.T) {
	_, mux, _ := newHub(t)
	id, key := enroll(t, mux, "lost")
	enroll(t, mux, "other")
	do(mux, "DELETE", "/v1/devices/"+id, setup, "")
	if w := do(mux, "GET", "/v1/devices", key, ""); w.Code != 401 {
		t.Fatalf("revoked key on list: got %d, want 401", w.Code)
	}
	if w := do(mux, "DELETE", "/v1/devices/"+id, key, ""); w.Code != 401 {
		t.Fatalf("revoked key on revoke: got %d, want 401", w.Code)
	}
}

func TestDeviceKeyCannotEnrollOrSetSwitch(t *testing.T) {
	_, mux, _ := newHub(t)
	_, key := enroll(t, mux, "phone")
	if w := do(mux, "POST", "/v1/devices", key, `{"name":"x"}`); w.Code != 401 {
		t.Fatalf("device key enrolling: got %d, want 401", w.Code)
	}
	if w := do(mux, "PUT", "/v1/devices/shared-token", key, `{"on":false}`); w.Code != 401 {
		t.Fatalf("device key switching shared token: got %d, want 401", w.Code)
	}
}

func TestSetupTokenRequiredToEnroll(t *testing.T) {
	_, mux, _ := newHub(t)
	if w := do(mux, "POST", "/v1/devices", "", `{"name":"x"}`); w.Code != 401 {
		t.Fatalf("no token: got %d", w.Code)
	}
	if w := do(mux, "POST", "/v1/devices", "wrong", `{"name":"x"}`); w.Code != 401 {
		t.Fatalf("wrong token: got %d", w.Code)
	}
	if w := do(mux, "POST", "/v1/devices", setup, `{"name":"   "}`); w.Code != 422 {
		t.Fatalf("blank name: got %d, want 422", w.Code)
	}
}

func TestSharedTokenSwitchPersists(t *testing.T) {
	d, mux, path := newHub(t)
	if !d.SharedTokenOn() {
		t.Fatal("shared token should be on by default")
	}
	if w := do(mux, "PUT", "/v1/devices/shared-token", setup, `{"on":false}`); w.Code != 204 {
		t.Fatalf("switch off: got %d", w.Code)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.SharedTokenOn() {
		t.Fatal("switch should survive a restart")
	}
}

func TestBadBodiesRejected(t *testing.T) {
	_, mux, _ := newHub(t)
	if w := do(mux, "PUT", "/v1/devices/shared-token", setup, `{}`); w.Code != 400 {
		t.Fatalf("missing on: got %d", w.Code)
	}
	if w := do(mux, "DELETE", "/v1/devices/nope", setup, ""); w.Code != 404 {
		t.Fatalf("unknown device: got %d", w.Code)
	}
}

func TestWhoReturnsTheLiveDeviceOnly(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	id, key, err := d.Enroll("phone")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := d.Who(key); !ok || got != id {
		t.Fatalf("Who(live key) = %q, %v; want %q, true", got, ok, id)
	}
	if _, ok := d.Who("not-a-key"); ok {
		t.Fatal("Who(unknown key) reported a device")
	}
	if err := d.Revoke(id); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Who(key); ok {
		t.Fatal("Who(revoked key) reported a device")
	}
}

func TestEnrollReadOnlyByRoute(t *testing.T) {
	d, mux, _ := newHub(t)
	w := do(mux, "POST", "/v1/devices", setup, `{"name":"house","readOnly":true}`)
	if w.Code != 201 {
		t.Fatalf("enrol read-only: %d %s", w.Code, w.Body)
	}
	var got struct{ Key string }
	json.Unmarshal(w.Body.Bytes(), &got)
	_, plain := enroll(t, mux, "phone")
	if !d.ReadOnly(got.Key) || d.ReadOnly(plain) || !d.Check(got.Key) {
		t.Fatal("read-only flag wrong")
	}
	if l := d.List(); !l[0].ReadOnly || l[1].ReadOnly {
		t.Fatalf("list: %+v", l)
	}
}
