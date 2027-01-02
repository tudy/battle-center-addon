package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWrapServesPageAndPassesApi(t *testing.T) {
	var reached string
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = r.URL.Path }))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<title>") {
		t.Fatalf("page: got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/ronin/tokens.css", nil))
	if rec.Code != 200 {
		t.Fatalf("tokens.css: got %d", rec.Code)
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/v1/feed", nil))
	if reached != "/v1/feed" {
		t.Fatalf("api not passed to the guard: reached %q", reached)
	}
}

// VF7: no page may be framed by another site or run a script that is not the hub's, and no answer is kept in a cache.
func TestEveryPageHasItsSecurityHeaders(t *testing.T) {
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/picture" {
			w.Header().Set("Cache-Control", "private")
		}
	}))
	get := func(path string) http.Header {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 {
			t.Errorf("%s: %d", path, rec.Code)
		}
		return rec.Header()
	}
	for _, p := range []string{"/", "/routines/", "/inbox/", "/home/", "/boards/", "/search/", "/pair/", "/share/abc", "/things", "/things/t1", "/cards.js", "/ronin/tokens.css"} {
		got := get(p)
		csp := got.Get("Content-Security-Policy")
		if got.Get("X-Frame-Options") != "DENY" || got.Get("Cache-Control") != "no-cache" || got.Get("X-Content-Type-Options") != "nosniff" ||
			!strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
			t.Errorf("%s: %v", p, got)
		}
		if p != "/boards/" && strings.Contains(strings.ReplaceAll(csp, "style-src 'self' 'unsafe-inline'", ""), "unsafe-inline") {
			t.Errorf("%s runs any script: %s", p, csp)
		}
	}
	if csp := get("/").Get("Content-Security-Policy"); !strings.Contains(csp, "'sha256-") {
		t.Errorf("the front page's own script is shut out: %s", csp)
	}
	if got := get("/v1/inbox"); got.Get("Cache-Control") != "no-store" {
		t.Errorf("an answer may be cached: %v", got)
	}
	if got := get("/v1/picture"); got.Get("Cache-Control") != "private" {
		t.Errorf("a call can no longer say how it is cached: %v", got)
	}
}

// hubserver-039: a folder without a page of its own is not listed.
func TestNoFolderIsListed(t *testing.T) {
	h := Wrap(http.NotFoundHandler())
	for p, want := range map[string]int{"/ronin/": 404, "/ronin/fonts/": 404, "/search/": 200, "/search": 301, "/routines/": 200} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code != want || strings.Contains(rec.Body.String(), "<pre>") {
			t.Errorf("%s: %d, want %d\n%.200s", p, rec.Code, want, rec.Body)
		}
	}
}
