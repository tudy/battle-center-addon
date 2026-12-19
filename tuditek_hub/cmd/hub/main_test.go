package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The journey: the wired hub answers its routes on 127.0.0.1 with a temp store; the key sits outside the data folder.
func TestWiredJourney(t *testing.T) {
	data := t.TempDir()
	h, err := newHub(t.Context(), cfg{
		Token:   "setup-token",
		DB:      filepath.Join(data, "sync.db"),
		Devices: filepath.Join(data, "devices.json"),
		People:  filepath.Join(data, "people.json"),
		Backup:  t.TempDir(),
		Key:     filepath.Join(t.TempDir(), "hub.key"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() }) // Windows cannot delete the temp folder while the store is open
	id, key, err := h.devices.Enroll("Test phone")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.people.Enroll("Owner", id); err != nil {
		t.Fatal(err)
	}
	get := func(path, bearer string) int {
		req := httptest.NewRequest("GET", path, nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, req)
		return rec.Code
	}
	cases := []struct {
		path, bearer string
		want         int
	}{
		{"/", "", http.StatusOK},
		{"/routines/", "", http.StatusOK},
		{"/v1/routines", key, http.StatusOK},
		{"/v1/routines/current", key, http.StatusOK},
		{"/v1/inbox", key, http.StatusOK},
		{"/v1/home", key, http.StatusOK},
		{"/v1/routines", "", http.StatusUnauthorized}, // the data stays behind the guard
	}
	for _, c := range cases {
		if got := get(c.path, c.bearer); got != c.want {
			t.Errorf("GET %s: got %d, want %d", c.path, got, c.want)
		}
	}
}

// With no KEY_PATH the hub still starts, and the daily sweep writes a plain backup instead of stopping.
func TestStartsWithoutKeyPath(t *testing.T) {
	data := t.TempDir()
	backup := t.TempDir()
	h, err := newHub(t.Context(), cfg{
		DB:      filepath.Join(data, "sync.db"),
		Devices: filepath.Join(data, "devices.json"),
		People:  filepath.Join(data, "people.json"),
		Backup:  backup,
	})
	if err != nil {
		t.Fatalf("the hub must start with no KEY_PATH: %v", err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	h.daily()
	if _, err := os.Stat(filepath.Join(backup, "sync-"+time.Now().Format("2006-01-02")+".sealed")); err != nil {
		t.Fatalf("no backup written with no key: %v", err)
	}
}

// A key inside the data folder is refused by LoadKey, so the hub starts without a key rather than stopping.
func TestKeyInsideDataFolderStartsWithoutKey(t *testing.T) {
	data := t.TempDir()
	h, err := newHub(t.Context(), cfg{
		DB:      filepath.Join(data, "sync.db"),
		Devices: filepath.Join(data, "devices.json"),
		People:  filepath.Join(data, "people.json"),
		Key:     filepath.Join(data, "hub.key"),
	})
	if err != nil {
		t.Fatalf("a key inside the data folder must not stop the hub: %v", err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
}

// run.sh makes the key on the first start and keeps it on the second; the hub binary is built from this repo.
func TestRunScriptMakesKeyOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("run.sh is the add-on's Linux shell script; file modes here are Unix-only")
	}
	bin := filepath.Join(t.TempDir(), "hub")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	key := filepath.Join(t.TempDir(), "hub.key")
	run := func() string {
		cmd := exec.Command("sh", "../../addon/run.sh")
		cmd.Env = append(os.Environ(), "HUB_BIN="+bin, "KEY_FILE="+key, "KEY_ONLY=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("run.sh: %v\n%s", err, out)
		}
		return string(out)
	}
	if out := run(); !strings.Contains(out, "Keep a copy outside Home Assistant") {
		t.Fatalf("the first start must say where the key is: %s", out)
	}
	first, err := os.ReadFile(key)
	if err != nil || len(first) == 0 {
		t.Fatalf("no key made: %v", err)
	}
	if st, _ := os.Stat(key); st.Mode().Perm() != 0o600 {
		t.Fatalf("key mode %v, want 600", st.Mode().Perm())
	}
	run()
	if second, _ := os.ReadFile(key); string(second) != string(first) {
		t.Fatal("the second start overwrote the key")
	}
}

// -newkey writes a key once and refuses to overwrite it (cross-platform: no file modes checked).
func TestNewKeyNeverOverwrites(t *testing.T) {
	key := filepath.Join(t.TempDir(), "hub.key")
	if code := newKey(key); code != 0 {
		t.Fatalf("first newKey exit %d", code)
	}
	first, _ := os.ReadFile(key)
	if code := newKey(key); code == 0 {
		t.Fatal("second newKey must refuse an existing key")
	}
	if second, _ := os.ReadFile(key); string(second) != string(first) {
		t.Fatal("newKey overwrote the key")
	}
}

func TestOnPortAddsThisHubsPort(t *testing.T) {
	got := onPort(cfg{PairHosts: "http://home.lan https://hub.example.ts.net/ http://other:9000"}, "8096").PairHosts
	if want := "http://home.lan:8096 https://hub.example.ts.net:8096 http://other:9000"; got != want {
		t.Fatalf("onPort = %q, want %q", got, want)
	}
}
