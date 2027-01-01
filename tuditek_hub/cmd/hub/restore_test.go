package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/crypt"
)

// OW3: the nightly backup and the key are enough to start the same hub again in an empty folder (docs/things/RESTORE.md).
func TestRestoreShowsTheSameThingsAndPictures(t *testing.T) {
	backup, keyPath := t.TempDir(), filepath.Join(t.TempDir(), "hub.key")
	if newKey(keyPath) != 0 {
		t.Fatal("no key")
	}
	start := func(data string) *hub {
		h, err := newHub(t.Context(), cfg{Token: "setup-token", DB: filepath.Join(data, "sync.db"), Devices: filepath.Join(data, "devices.json"),
			People: filepath.Join(data, "people.json"), Backup: backup, Key: keyPath})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close(); h.live.Close() })
		return h
	}
	phone := ""
	call := func(h *hub, method, path, ctype, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+phone)
		r.Header.Set("Content-Type", ctype)
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, rec.Code, want, rec.Body)
		}
		return rec.Body.String()
	}

	old := start(t.TempDir())
	id, devKey, err := old.devices.Enroll("test-phone")
	if err != nil {
		t.Fatal(err)
	}
	phone = devKey
	if _, err := old.people.Enroll("Test person", id); err != nil {
		t.Fatal(err)
	}
	call(old, "PUT", "/v1/things/places/desk", "application/json", `{"name":"Desk","parentId":"office"}`, 201)
	call(old, "PUT", "/v1/things/t1", "application/json", `{"name":"Mirrorless camera","placeId":"desk","price":184900}`, 201)
	var pic, form bytes.Buffer
	png.Encode(&pic, image.NewGray(image.Rect(0, 0, 400, 300)))
	w := multipart.NewWriter(&form)
	w.WriteField("kind", "photo")
	part, _ := w.CreateFormFile("file", "camera.png")
	part.Write(pic.Bytes())
	w.Close()
	var got struct {
		Thing struct{ Files []struct{ SHA256 string } }
	}
	json.Unmarshal([]byte(call(old, "POST", "/v1/things/t1/files", w.FormDataContentType(), form.String(), 201)), &got)
	photo := "/v1/things/t1/files/" + got.Thing.Files[0].SHA256
	things := call(old, "GET", "/v1/things", "", "", 200)
	old.daily()
	if b := call(old, "GET", "/v1/health", "", "", 200); !strings.Contains(b, `"ok":true`) || !strings.Contains(b, `"files":1`) {
		t.Fatalf("health: %s", b)
	}

	wrong := filepath.Join(t.TempDir(), "other.key")
	k, _ := crypt.NewKey()
	crypt.SaveKey(wrong, k)
	data := t.TempDir()
	if restore(backup, wrong, data) == 0 {
		t.Fatal("restored with another key")
	}
	if left, _ := os.ReadDir(data); len(left) != 0 {
		t.Errorf("another key left %v behind", left)
	}
	if restore(backup, keyPath, data) != 0 {
		t.Fatal("restore failed")
	}
	again := start(data)
	if b := call(again, "GET", "/v1/things", "", "", 200); b != things {
		t.Errorf("things after the restore:\n%s\nbefore:\n%s", b, things)
	}
	if b := call(again, "GET", photo, "", "", 200); b != pic.String() {
		t.Error("the photo isn't the one sent")
	}
	call(again, "GET", photo+"?size=small", "", "", 200) // made again, it is not in the backup
	if restore(backup, keyPath, data) == 0 {
		t.Error("a second restore wrote over the data")
	}
}
