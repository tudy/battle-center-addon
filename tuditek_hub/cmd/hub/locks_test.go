package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// VF7: the live home today. One person, their phone linked to them; the TV and the PC linked to nobody. No new lock may
// shut one of them out of tasks or routines, on either port, and the phone sees what the others write.
func TestTheNewLocksKeepTheHomeWorking(t *testing.T) {
	data := t.TempDir()
	h, err := newHub(t.Context(), cfg{
		Token: "setup-token", DB: filepath.Join(data, "sync.db"), Devices: filepath.Join(data, "devices.json"),
		People: filepath.Join(data, "people.json"), Backup: t.TempDir(), Key: filepath.Join(t.TempDir(), "hub.key"),
		ShadowPort: "8096", HAToken: "test", HAAPI: "http://127.0.0.1:1", HAWS: "ws://127.0.0.1:1",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	if _, err := h.shadow.Refresh(); err != nil {
		t.Fatal(err)
	}
	ids, keys := map[string]string{}, map[string]string{"owner": "setup-token"}
	for _, n := range []string{"phone", "tv", "pc"} {
		if ids[n], keys[n], err = h.devices.Enroll(n); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.people.Enroll("Test person", ids["phone"]); err != nil {
		t.Fatal(err)
	}
	for port, on := range map[string]http.Handler{"8097": h.handler, "8096": h.shadowHandler} {
		call := func(want int, as, method, path, body string) string {
			t.Helper()
			r := httptest.NewRequest(method, path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+keys[as])
			rec := httptest.NewRecorder()
			on.ServeHTTP(rec, r)
			if rec.Code != want {
				t.Errorf("%s: %s, %s %s: %d, want %d: %s", port, as, method, path, rec.Code, want, rec.Body)
			}
			return rec.Body.String()
		}
		for _, as := range []string{"phone", "tv", "pc", "owner"} {
			call(200, as, "POST", "/v1/changes", `{"changes":[
				{"table":"tasks","id":"task-`+as+`","updatedAt":5,"deviceId":"`+as+`","data":{"id":"task-`+as+`","title":"Water the plant"}},
				{"table":"routines","id":"routine-`+as+`","updatedAt":5,"deviceId":"`+as+`","data":{"id":"routine-`+as+`","name":"Morning"}},
				{"table":"steps","id":"step-`+as+`","updatedAt":5,"deviceId":"`+as+`","data":{"id":"step-`+as+`","routineId":"routine-`+as+`","name":"Stretch","order":1}}]}`)
			call(422, as, "POST", "/v1/changes", `{"changes":[{"table":"inbox_replies","id":"r1","updatedAt":5,"deviceId":"x","data":{"text":"sent by nobody"}}]}`)
			call(200, as, "GET", "/v1/routines/current", "")
			call(200, as, "GET", "/v1/tv/routine", "")
			call(200, as, "GET", "/v1/cards", "")
		}
		for _, as := range []string{"phone", "tv", "pc", "owner"} {
			tasks, routines, changes := call(200, as, "GET", "/v1/tasks", ""), call(200, as, "GET", "/v1/routines", ""), call(200, as, "GET", "/v1/changes?since=0", "")
			for _, from := range []string{"phone", "tv", "pc", "owner"} {
				if !strings.Contains(tasks, "task-"+from) || !strings.Contains(routines, "routine-"+from) || !strings.Contains(changes, "step-"+from) {
					t.Errorf("%s: %s no longer sees what %s wrote", port, as, from)
				}
			}
		}
		call(200, "phone", "GET", "/v1/inbox", "")
		// A removal on one port counts on both, and its card's button brings the device back.
		call(403, "tv", "DELETE", "/v1/devices/"+ids["phone"], "")
		call(204, "phone", "DELETE", "/v1/devices/"+ids["tv"], "")
		call(401, "tv", "GET", "/v1/tasks", "")
		if cs := call(200, "phone", "GET", "/v1/cards", ""); !strings.Contains(cs, "tv was removed") || !strings.Contains(cs, "device.restore") {
			t.Errorf("%s: no card with Undo: %s", port, cs)
		}
		call(200, "phone", "POST", "/v1/actions", `{"key":"undo-`+port+`","kind":"device.restore","args":{"id":"`+ids["tv"]+`"}}`)
		call(200, "tv", "GET", "/v1/tasks", "")
	}
}
