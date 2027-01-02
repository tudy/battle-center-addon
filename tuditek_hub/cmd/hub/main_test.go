package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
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
		{"/v1/tv/routine", key, http.StatusOK},
		{"/v1/tv/routine", "", http.StatusUnauthorized},
	}
	for _, c := range cases {
		if got := get(c.path, c.bearer); got != c.want {
			t.Errorf("GET %s: got %d, want %d", c.path, got, c.want)
		}
	}
}

// BCX6h: the wired hub links a paired phone to its person, so the inbox opens; a House device still gets 403.
func TestPairedPhoneOpensInbox(t *testing.T) {
	data := t.TempDir()
	h, err := newHub(t.Context(), cfg{
		Token: "setup-token", DB: filepath.Join(data, "sync.db"), Devices: filepath.Join(data, "devices.json"),
		People: filepath.Join(data, "people.json"), Backup: t.TempDir(), Key: filepath.Join(t.TempDir(), "hub.key"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	call := func(method, path, bearer, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, req)
		return rec
	}
	pair := func(body, name string) (id, key string) {
		var m struct{ Payload struct{ Code string } }
		json.Unmarshal(call("POST", "/v1/pair/code", "setup-token", body).Body.Bytes(), &m)
		var got struct{ ID, Key string }
		rec := call("POST", "/v1/pair/claim", "", `{"code":"`+m.Payload.Code+`","name":"`+name+`"}`)
		json.Unmarshal(rec.Body.Bytes(), &got)
		if rec.Code != 201 {
			t.Fatalf("claim %s: %d %s", name, rec.Code, rec.Body)
		}
		return got.ID, got.Key
	}
	phone, phoneKey := pair(`{"name":"Test person"}`, "test-phone")
	if p, ok := h.people.ByDevice(phone); !ok || p.Name != "Test person" {
		t.Fatal("the claimed phone is nobody's")
	}
	if rec := call("GET", "/v1/inbox", phoneKey, ""); rec.Code != http.StatusOK {
		t.Fatalf("paired phone on /v1/inbox: %d %s", rec.Code, rec.Body)
	}
	_, tabletKey := pair("", "test-tablet")
	if rec := call("GET", "/v1/inbox", tabletKey, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("House tablet on /v1/inbox: %d", rec.Code)
	}
	if rec := call("PUT", "/v1/pair/devices/"+phone, "setup-token", `{}`); rec.Code != http.StatusNoContent {
		t.Fatalf("give the phone to the house: %d", rec.Code)
	}
	if rec := call("GET", "/v1/inbox", phoneKey, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("a phone given to the house keeps the inbox: %d", rec.Code)
	}
}

// BCPF2: through the wired hub, one search finds a sealed message by its text and by its chat's name, for its owner's
// own device only, and nothing it opened reaches the data folder.
func TestSearchFindsSealedMessages(t *testing.T) {
	data := t.TempDir()
	keyPath := filepath.Join(t.TempDir(), "hub.key")
	if code := newKey(keyPath); code != 0 {
		t.Fatal("no key made")
	}
	h, err := newHub(t.Context(), cfg{
		Token: "setup-token", DB: filepath.Join(data, "sync.db"), Devices: filepath.Join(data, "devices.json"),
		People: filepath.Join(data, "people.json"), Backup: t.TempDir(), Key: keyPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	call := func(method, path, bearer, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+bearer)
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, req)
		return rec
	}
	pair := func(body, name string) string {
		var m struct{ Payload struct{ Code string } }
		json.Unmarshal(call("POST", "/v1/pair/code", "setup-token", body).Body.Bytes(), &m)
		var got struct{ Key string }
		rec := call("POST", "/v1/pair/claim", "", `{"code":"`+m.Payload.Code+`","name":"`+name+`"}`)
		json.Unmarshal(rec.Body.Bytes(), &got)
		if rec.Code != 201 {
			t.Fatalf("claim %s: %d %s", name, rec.Code, rec.Body)
		}
		return got.Key
	}
	phone, other, tablet := pair(`{"name":"Test person"}`, "test-phone"), pair(`{"name":"Someone else"}`, "other-phone"), pair("", "test-tablet")
	post := fmt.Sprintf(`{"packageName":"com.whatsapp","conversationId":"c7","conversationName":"Quarry club","sender":"Robin",
		"text":"Bring the zeppelin tickets","postedAt":%d,"group":true}`, time.Now().UnixMilli())
	if rec := call("POST", "/v1/inbox", phone, post); rec.Code != 200 {
		t.Fatalf("post: %d %s", rec.Code, rec.Body)
	}
	const open = `"open":"/inbox/whatsapp/c7"`
	for _, c := range []struct {
		name, query, key string
		found            bool
	}{
		{"by part of a word of its text", "q=zepp&include=inbox", phone, true},
		{"by its chat's name", "q=quarry&include=inbox", phone, true},
		{"without include=inbox", "q=zepp", phone, false},
		{"another person", "q=zepp&include=inbox", other, false},
		{"a House device", "q=zepp&include=inbox", tablet, false},
		{"the household token", "q=zepp&include=inbox", "setup-token", false},
	} {
		rec := call("GET", "/v1/search?"+c.query, c.key, "")
		if rec.Code != 200 || strings.Contains(rec.Body.String(), open) != c.found {
			t.Errorf("%s: want found=%v, got %d %s", c.name, c.found, rec.Code, rec.Body)
		}
	}
	files, err := os.ReadDir(data)
	if err != nil || len(files) == 0 {
		t.Fatalf("no data folder to look in: %v", err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join(data, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range []string{"zeppelin", "Quarry", "Robin"} {
			if strings.Contains(string(raw), word) {
				t.Errorf("%s holds %q in plain text", f.Name(), word)
			}
		}
	}
}

// With no KEY_PATH the hub still starts. It writes no backup, which would be a plain one, cleans nothing up, and a card says why (VF14).
func TestStartsWithoutKeyPath(t *testing.T) {
	data := t.TempDir()
	backup := t.TempDir()
	h, err := newHub(t.Context(), cfg{
		DB:      filepath.Join(data, "sync.db"),
		Devices: filepath.Join(data, "devices.json"),
		People:  filepath.Join(data, "people.json"),
		Backup:  backup,
		Token:   "setup-token",
	})
	if err != nil {
		t.Fatalf("the hub must start with no KEY_PATH: %v", err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	old := []store.Change{{Table: "tasks", ID: "t", UpdatedAt: 1, DeviceID: "d"}, {Table: "tasks", ID: "t", UpdatedAt: 2, DeviceID: "d"}}
	if _, err := h.live.Add(old); err != nil {
		t.Fatal(err)
	}
	h.daily()
	if all, _ := filepath.Glob(filepath.Join(backup, "*.sealed*")); len(all) != 0 {
		t.Fatalf("written with no key: %v", all)
	}
	if cs, _, err := h.live.Since(0); err != nil || len(cs) < 2 {
		t.Errorf("history was removed on a night without a copy: %v %v", cs, err)
	}
	r := httptest.NewRequest("GET", "/v1/cards", nil)
	r.Header.Set("Authorization", "Bearer setup-token")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, r)
	if !strings.Contains(rec.Body.String(), "Backup stopped: key missing") {
		t.Errorf("the apps' cards do not say so: %d %s", rec.Code, rec.Body)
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

// BCPB1: in a home with one person, that person's device keeps every row that names nobody (sent before it was linked,
// sent by a device linked to nobody, or written by the hub itself). A second person ends that.
func TestTheOnlyPersonKeepsRowsThatNameNobody(t *testing.T) {
	data := t.TempDir()
	h, err := newHub(t.Context(), cfg{
		Token: "setup-token", DB: filepath.Join(data, "sync.db"), Devices: filepath.Join(data, "devices.json"),
		People: filepath.Join(data, "people.json"), Backup: t.TempDir(), Key: filepath.Join(t.TempDir(), "hub.key"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	call := func(method, path, bearer, body string) string {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+bearer)
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, req)
		if rec.Code >= 300 {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	phoneID, phone, err := h.devices.Enroll("phone")
	if err != nil {
		t.Fatal(err)
	}
	call("POST", "/v1/changes", phone, `{"changes":[{"table":"tasks","id":"task-before","updatedAt":1,"deviceId":"p","data":{"id":"task-before","title":"Zinnia"}}]}`)
	call("POST", "/v1/share", "setup-token", `{"kind":"text","text":"Zinnia seeds"}`)
	if _, err := h.live.Add([]store.Change{{Table: "runs", ID: "run-by-hub", UpdatedAt: 2, DeviceID: "hub", Data: json.RawMessage(`{"id":"run-by-hub"}`)},
		{Table: "tasks", ID: "task-of-a-stranger", UpdatedAt: 2, DeviceID: "p", Data: json.RawMessage(`{"id":"task-of-a-stranger","owner":"someone"}`)}}); err != nil {
		t.Fatal(err)
	}
	me, err := h.people.Enroll("Test person", "")
	if err != nil {
		t.Fatal(err)
	}
	call("PUT", "/v1/pair/devices/"+phoneID, "setup-token", `{"person":"`+me.ID+`"}`)

	check := func(when string, want bool) {
		changes := call("GET", "/v1/changes?since=0", phone, "")
		for name, got := range map[string]bool{
			"the task in the change log": strings.Contains(changes, "task-before"),
			"the hub's own run":          strings.Contains(changes, "run-by-hub"),
			"the task in the task list":  strings.Contains(call("GET", "/v1/tasks", phone, ""), "task-before"),
			"the task in search":         strings.Contains(call("GET", "/v1/search?q=zinnia", phone, ""), "task-before"),
			"the share":                  strings.Contains(call("GET", "/v1/share?status=waiting", phone, ""), "Zinnia seeds"),
		} {
			if got != want {
				t.Errorf("%s: %s seen = %v, want %v", when, name, got, want)
			}
		}
		if strings.Contains(changes, "task-of-a-stranger") {
			t.Errorf("%s: a row that names somebody else is seen", when)
		}
	}
	check("one person", true)
	if _, err := h.people.Enroll("Someone else", ""); err != nil {
		t.Fatal(err)
	}
	check("two people", false)
}
