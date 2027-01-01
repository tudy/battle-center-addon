package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io/fs"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
)

// OW2: things live in the live store on both ports, out of every sync, away from house devices, and out of every log.
func TestThingsOnBothPorts(t *testing.T) {
	const serial = "SN-INVENTED-7781"
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	data := t.TempDir()
	c := cfg{
		Token: "setup-token", DB: filepath.Join(data, "sync.db"), Devices: filepath.Join(data, "devices.json"),
		People: filepath.Join(data, "people.json"), Backup: t.TempDir(), Key: filepath.Join(t.TempDir(), "hub.key"),
		ShadowPort: "8096", HAToken: "test", HAAPI: "http://127.0.0.1:1", HAWS: "ws://127.0.0.1:1",
	}
	start := func() *hub {
		h, err := newHub(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.shadow.Refresh(); err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := start()
	t.Cleanup(func() { h.Close(); h.live.Close() })
	ports := func() map[string]http.Handler {
		return map[string]http.Handler{"8097": h.handler, "8096": h.shadowHandler}
	}
	send := func(port http.Handler, key, method, path, ctype, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Content-Type", ctype)
		rec := httptest.NewRecorder()
		port.ServeHTTP(rec, r)
		return rec
	}
	call := func(port http.Handler, key, method, path, body string, want int) string {
		t.Helper()
		rec := send(port, key, method, path, "application/json", body)
		if rec.Code != want {
			t.Errorf("%s %s: %d, want %d: %s", method, path, rec.Code, want, rec.Body)
		}
		return rec.Body.String()
	}
	device := func(name string) (id, key string) {
		id, key, err := h.devices.Enroll(name)
		if err != nil {
			t.Fatal(err)
		}
		return id, key
	}
	phoneID, phone := device("test-phone")
	_, tablet := device("test-tablet")
	if _, err := h.people.Enroll("Test person", phoneID); err != nil {
		t.Fatal(err)
	}

	// Added on 8096, with a photo.
	p96 := h.shadowHandler
	call(p96, phone, "PUT", "/v1/things/places/desk", `{"name":"Desk","parentId":"office"}`, 201)
	call(p96, phone, "PUT", "/v1/things/t1", `{"name":"Mirrorless camera","placeId":"desk","price":184900,"tags":["Insured"],"model":"CAM-7","serial":"`+serial+`"}`, 201)
	var pic, form bytes.Buffer
	png.Encode(&pic, image.NewGray(image.Rect(0, 0, 40, 30)))
	w := multipart.NewWriter(&form)
	w.WriteField("kind", "photo")
	part, _ := w.CreateFormFile("file", "camera.png")
	part.Write(pic.Bytes())
	w.Close()
	rec := send(p96, phone, "POST", "/v1/things/t1/files", w.FormDataContentType(), form.String())
	var got struct {
		Thing struct{ Files []struct{ SHA256 string } }
	}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != 201 || len(got.Thing.Files) != 1 {
		t.Fatalf("photo: %d %s", rec.Code, rec.Body)
	}
	photo := "/v1/things/t1/files/" + got.Thing.Files[0].SHA256

	check := func(when string) {
		t.Helper()
		for port, on := range ports() {
			at := when + ", " + port + ": "
			if b := call(on, phone, "GET", "/v1/things", "", 200); !strings.Contains(b, serial) || !strings.Contains(b, `"desk"`) {
				t.Error(at + "the thing or its place is missing")
			}
			if b := call(on, phone, "GET", photo, "", 200); b != pic.String() {
				t.Error(at + "the photo isn't the one sent")
			}
			call(on, phone, "GET", photo+"?size=small", "", 200)
			call(on, phone, "GET", strings.Replace(photo, "/v1/things/t1", "/v1", 1), "", 404) // no share names it
			for _, q := range []string{"mirrorless", "desk", "insured", "cam", serial} {
				if b := call(on, phone, "GET", "/v1/search?q="+q, "", 200); !strings.Contains(b, `"group":"things"`) {
					t.Errorf("%ssearch for %s: %s", at, q, b)
				}
				if b := call(on, "setup-token", "GET", "/v1/search?q="+q, "", 200); !strings.Contains(b, `"group":"things"`) {
					t.Errorf("%sthe owner's search for %s: %s", at, q, b)
				}
				if b := call(on, tablet, "GET", "/v1/search?q="+q, "", 200); strings.Contains(b, "Mirrorless") {
					t.Errorf("%sa house device found %s: %s", at, q, b)
				}
			}
			for _, key := range []string{phone, tablet, "setup-token"} {
				if b := call(on, key, "GET", "/v1/changes?since=0", "", 200); strings.Contains(b, `"things"`) || strings.Contains(b, "thing_places") || strings.Contains(b, serial) {
					t.Errorf("%s/v1/changes gives things: %s", at, b)
				}
			}
			for _, tbl := range []string{"things", "thing_places", "thing_reminders"} {
				call(on, phone, "POST", "/v1/changes", `{"changes":[{"table":"`+tbl+`","id":"x","updatedAt":1,"deviceId":"d","data":{}}]}`, 403)
			}
			for _, x := range [][2]string{{"GET", "/v1/things"}, {"PUT", "/v1/things/t2"}, {"PATCH", "/v1/things/t1"}, {"POST", "/v1/things/t1/files"},
				{"GET", photo}, {"POST", "/v1/things/t1/jobs/j1/done"}, {"PUT", "/v1/things/places/car"}} {
				if b := call(on, tablet, x[0], x[1], "{}", 403); strings.TrimSpace(b) != `{"error":"house"}` {
					t.Errorf("%sa house device on %s: %s", at, x[1], b)
				}
			}
			if b := call(on, tablet, "GET", "/v1/search?q=vacuum", "", 200); !strings.Contains(b, `"tasks"`) {
				t.Error(at + "a house device lost the tasks in its search")
			}
		}
	}
	task := `{"changes":[{"table":"tasks","id":"k","updatedAt":1,"deviceId":"d","data":{"id":"k","title":"Vacuum the rug","done":false}}]}`
	for _, on := range ports() {
		call(on, phone, "POST", "/v1/changes", task, 200)
	}
	check("added")
	// A change on one port is found on the other at once.
	call(h.handler, phone, "PATCH", "/v1/things/t1", `{"v":2,"set":{"note":"blue strap","serial":"`+serial+`"}}`, 200)
	call(p96, phone, "PATCH", "/v1/things/t1", `{"v":2,"set":{"serial":"`+serial+`-B"}}`, 409)
	call(p96, phone, "PATCH", "/v1/things/t1", `{"v":3,"set":{"serial":5,"note":"`+serial+`"}}`, 422)

	h.Close()
	h.live.Close()
	h = start()
	check("after a restart")

	if err := os.MkdirAll(filepath.Join(data, "replay"), 0o700); err != nil { // the recorder doesn't make it
		t.Fatal(err)
	}
	h.rec.Line(mirror.Line{Type: "snapshot", T: time.Now().UnixMilli(), Local: time.Now().Format("2006-01-02T15:04:05")})
	recorded := 0
	filepath.WalkDir(data, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), "sync.db") {
			return err
		}
		if strings.Contains(path, "replay") {
			recorded++
		}
		if b, _ := os.ReadFile(path); bytes.Contains(b, []byte(serial)) {
			t.Errorf("the serial number is in %s", path)
		}
		return nil
	})
	if recorded == 0 {
		t.Error("no replay was written, so nothing was looked at")
	}
	if strings.Contains(logged.String(), serial) || strings.Contains(logged.String(), "184900") {
		t.Errorf("the log holds a serial number or a price: %s", logged.String())
	}
}
