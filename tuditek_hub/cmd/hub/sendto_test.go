package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bufio"
)

// VG1: the whole hub over real connections on 127.0.0.1, with made-up devices. A capture on the PC is on the phone in under 3
// seconds; a magnet shared on the phone is in the PC's queue, sent as today's phone sends it; a receipt is on a thing.
func TestSendTo(t *testing.T) {
	c := testCfg(t)
	h, err := newHub(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	srv := httptest.NewServer(h.handler)
	t.Cleanup(srv.Close)
	open := func(key, method, path, ctype, body string) *http.Response {
		t.Helper()
		q, _ := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader(body))
		q.Header.Set("Authorization", "Bearer "+key)
		q.Header.Set("Content-Type", ctype)
		r, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode >= 300 {
			b, _ := io.ReadAll(r.Body)
			t.Fatalf("%s %s: %d %s", method, path, r.StatusCode, b)
		}
		return r
	}
	call := func(key, method, path, ctype, body string) string {
		t.Helper()
		r := open(key, method, path, ctype, body)
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return string(b)
	}
	const js = "application/json"
	phone, phoneKey, _ := h.devices.Enroll("s25")
	owner, _ := h.people.Enroll("Owner", phone)
	pc, pcKey, _ := h.devices.Enroll("pc")
	_ = h.people.Link(owner.ID, pc)

	// The phone is open and listens, and its app takes things.
	line := open(phoneKey, "GET", "/v1/live?as=phone", "", "")
	t.Cleanup(func() { line.Body.Close() })
	said := make(chan string, 100)
	go func() {
		for sc := bufio.NewScanner(line.Body); sc.Scan(); {
			said <- sc.Text()
		}
	}()
	hear := func(word string) {
		t.Helper()
		for end := time.After(5 * time.Second); ; {
			select {
			case s := <-said:
				if strings.Contains(s, word) {
					return
				}
			case <-end:
				t.Fatalf("the phone never heard %q", word)
			}
		}
	}
	hear("event: hello")
	call(phoneKey, "GET", "/v1/share/sent?as=phone", "", "")

	var targets struct {
		Targets []struct {
			Target json.RawMessage
			Name   string
		}
	}
	_ = json.Unmarshal([]byte(call(pcKey, "GET", "/v1/share/targets?kind=image&ext=png", "", "")), &targets)
	if len(targets.Targets) == 0 || targets.Targets[0].Name != "Phone" {
		t.Fatalf("the PC's list: %+v", targets)
	}
	var pic bytes.Buffer
	_ = png.Encode(&pic, image.NewGray(image.Rect(0, 0, 3440, 1440)))
	form := func(data []byte, target, fields string) (string, string) {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		_ = w.WriteField("target", target)
		_ = w.WriteField("fields", fields)
		p, _ := w.CreateFormFile("file", "capture.png")
		_, _ = p.Write(data)
		w.Close()
		return w.FormDataContentType(), b.String()
	}
	ct, body := form(pic.Bytes(), string(targets.Targets[0].Target), "")
	at := time.Now()
	call(pcKey, "POST", "/v1/share", ct, body)
	hear(`"sent"`)
	var sent []struct{ ID, FileRef string }
	_ = json.Unmarshal([]byte(call(phoneKey, "GET", "/v1/share/sent?as=phone", "", "")), &sent)
	if len(sent) != 1 {
		t.Fatalf("on its way: %+v", sent)
	}
	got := call(phoneKey, "GET", "/v1/files/"+strings.TrimPrefix(sent[0].FileRef, "sha256:"), "", "")
	took := time.Since(at)
	if got != pic.String() {
		t.Error("the phone has another picture")
	}
	t.Logf("a capture is on the phone after %v", took)
	if took > 3*time.Second {
		t.Errorf("a capture took %v", took)
	}
	rings := call(phoneKey, "GET", "/v1/live/alerts", "", "")
	for !strings.Contains(rings, "sent:"+sent[0].ID) { // "sent" is said at once, who rings up to a quarter of a second later
		hear(`"alerts"`)
		rings = call(phoneKey, "GET", "/v1/live/alerts", "", "")
	}
	if strings.Contains(rings, "capture.png") {
		t.Errorf("what rings on the phone: %s", rings)
	}
	if s := call(pcKey, "GET", "/v1/live/alerts", "", ""); strings.Contains(s, "sent:") {
		t.Errorf("it rings on the PC that sent it: %s", s)
	}
	call(phoneKey, "POST", "/v1/share/"+sent[0].ID+"/took", "", "")

	// The magnet, as today's phone does it: share, then file the suggestion as it is.
	call(pcKey, "POST", "/v1/sources/pc/cards", js, `{"name":"PC","cards":[]}`)
	magnet := "magnet:?xt=urn:btih:c12fe1c06bba254a9dc9f519b335aa7c1367a88a&dn=Harbour"
	b, _ := json.Marshal(map[string]string{"kind": "text", "text": magnet})
	var share struct {
		ID         string
		Suggestion json.RawMessage
	}
	_ = json.Unmarshal([]byte(call(phoneKey, "POST", "/v1/share", js, string(b))), &share)
	call(phoneKey, "POST", "/v1/share/"+share.ID+"/file", js, string(share.Suggestion))
	var queue []struct {
		Kind string
		Args struct{ Magnet string }
	}
	_ = json.Unmarshal([]byte(call(pcKey, "GET", "/v1/actions/pending?device=pc", "", "")), &queue)
	if len(queue) != 1 || queue[0].Kind != "pc.torrent.add" || queue[0].Args.Magnet != magnet {
		t.Errorf("the PC's queue: %+v", queue)
	}

	// The receipt.
	call(phoneKey, "PUT", "/v1/things/t1", js, `{"name":"Kettle"}`)
	var small bytes.Buffer
	_ = png.Encode(&small, image.NewGray(image.Rect(0, 0, 40, 30)))
	ct, body = form(small.Bytes(), `{"type":"thing","thing":"t1"}`, `{"warranty":"2028-12-24"}`)
	if s := call(phoneKey, "POST", "/v1/share", ct, body); !strings.Contains(s, `"filed"`) {
		t.Errorf("the receipt: %s", s)
	}
	if s := call(phoneKey, "GET", "/v1/things", "", ""); !strings.Contains(s, "2028-12-24") || !strings.Contains(s, `"receipt"`) {
		t.Errorf("the thing: %s", s)
	}
}
