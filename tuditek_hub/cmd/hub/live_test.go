package main

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// VL2, eco-002: the whole hub over real connections on 127.0.0.1, with a made-up Home Assistant that says when it was asked to
// wake the phone. Measured: a change to every other open line, and an alert to a phone that is closed.
func TestAChangeIsEverywhereWithinASecond(t *testing.T) {
	type call struct {
		at         time.Time
		path, body string
	}
	nudged := make(chan call, 20)
	house := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		nudged <- call{time.Now(), r.URL.Path, string(b)}
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(house.Close)
	c := testCfg(t)
	c.HAAPI = house.URL
	h, err := newHub(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(); h.live.Close() })
	srv := httptest.NewServer(h.handler)
	t.Cleanup(srv.Close)

	send := func(key, method, path, body string) (*http.Response, error) {
		q, _ := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader(body))
		q.Header.Set("Authorization", "Bearer "+key)
		return http.DefaultClient.Do(q)
	}
	call1 := func(key, method, path, body string) string {
		t.Helper()
		r, err := send(key, method, path, body)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode >= 300 {
			t.Fatalf("%s %s: %d %s", method, path, r.StatusCode, b)
		}
		return string(b)
	}
	phone, phoneKey, _ := h.devices.Enroll("s25")
	owner, _ := h.people.Enroll("Owner", phone)
	pc, pcKey, _ := h.devices.Enroll("pc")
	_ = h.people.Link(owner.ID, pc)

	// What the lines hear: the words of each changed event, with when.
	type heard struct {
		line int
		at   time.Time
		what string
	}
	ears := make(chan heard, 1000)
	const lines = 12
	ready := make(chan struct{}, lines)
	for i := range lines {
		_, key, err := h.devices.Enroll(fmt.Sprintf("wall-%d", i))
		if err != nil {
			t.Fatal(err)
		}
		r, err := send(key, "GET", "/v1/live?as=tablet", "")
		if err != nil || r.StatusCode != 200 {
			t.Fatalf("line %d: %v %v", i, r, err)
		}
		t.Cleanup(func() { r.Body.Close() })
		go func() {
			sc := bufio.NewScanner(r.Body)
			for sc.Scan() {
				if sc.Text() == "event: hello" {
					ready <- struct{}{}
				}
				if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
					ears <- heard{i, time.Now(), d}
				}
			}
		}()
	}
	for range lines {
		<-ready
	}
	// all waits until every line heard word, and says how long the last one took since at.
	all := func(word string, at time.Time) time.Duration {
		t.Helper()
		got := map[int]time.Duration{}
		for end := time.After(5 * time.Second); len(got) < lines; {
			select {
			case e := <-ears:
				if _, had := got[e.line]; !had && strings.Contains(e.what, word) && e.at.After(at) {
					got[e.line] = e.at.Sub(at)
				}
			case <-end:
				t.Fatalf("%q reached %d of %d lines in 5 s", word, len(got), lines)
			}
		}
		worst := time.Duration(0)
		for _, d := range got {
			worst = max(worst, d)
		}
		return worst
	}

	call1(phoneKey, "PUT", "/v1/live/push", `{"as":"phone","service":"mobile_app_s25"}`)
	if first := <-nudged; first.path != "/services/notify/mobile_app_s25" || strings.ReplaceAll(first.body, " ", "") != `{"message":"tuditek_nudge"}` {
		t.Fatalf("the try: %+v", first)
	}
	call1(phoneKey, "GET", "/v1/live/alerts?nudged=1", "")

	at := time.Now()
	call1(phoneKey, "POST", "/v1/changes", fmt.Sprintf(`{"changes":[{"table":"tasks","id":"t1","updatedAt":%d,"deviceId":"s25","data":{"id":"t1","title":"Milk","done":false}}]}`, at.UnixMilli()))
	worst := all(`"tasks"`, at)
	t.Logf("a task: on all %d other open lines after %v", lines, worst)
	if worst > time.Second {
		t.Errorf("a change took %v", worst)
	}

	// A render, a download or a parcel: a card from the PC that names who rings. Same road, no second one.
	quiet := func() { // the other alerts of a new hub: answered and out of the way
		t.Helper()
		for {
			select {
			case <-nudged:
				call1(phoneKey, "GET", "/v1/live/alerts?nudged=1", "")
			case <-time.After(700 * time.Millisecond):
				return
			}
		}
	}
	cards := ""
	for _, title := range []string{"Render finished", "Torrent finished"} {
		if cards != "" {
			cards += ","
		}
		cards += fmt.Sprintf(`{"id":%q,"kind":"list","lane":"today","title":%q,"alert":["phone","watch"],"ring":"job-1"}`, title[:6], title)
		quiet()
		at = time.Now()
		call1(pcKey, "POST", "/v1/sources/pc/cards", `{"name":"PC","cards":[`+cards+`]}`)
		worst = all(`"cards"`, at)
		t.Logf("%s on the PC: on all %d open lines after %v", title, lines, worst)
		if worst > time.Second {
			t.Errorf("a PC card took %v", worst)
		}
		select {
		case n := <-nudged:
			t.Logf("%s: the closed phone was woken after %v", title, n.at.Sub(at))
			if n.at.Sub(at) > 10*time.Second || n.path != "/services/notify/mobile_app_s25" {
				t.Errorf("woken: %+v", n)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the closed phone was not woken for %s", title)
		}
		if got := call1(phoneKey, "GET", "/v1/live/alerts?nudged=1", ""); !strings.Contains(got, title) {
			t.Errorf("what rings: %s", got)
		}
	}

	quiet()
	// The copy for Preview apps has lines of its own, and never wakes a phone: one alert, one nudge.
	q := httptest.NewRequest("PUT", "/v1/live/push", strings.NewReader(`{"as":"phone","service":"mobile_app_s25"}`))
	q.Header.Set("Authorization", "Bearer "+phoneKey)
	w := httptest.NewRecorder()
	h.shadow.ServeHTTP(w, q)
	if w.Code >= 300 {
		t.Fatalf("the copy: %d %s", w.Code, w.Body)
	}
	select {
	case n := <-nudged:
		t.Errorf("the copy woke the phone: %+v", n)
	case <-time.After(time.Second):
	}
}
