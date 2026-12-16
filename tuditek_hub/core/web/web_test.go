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
