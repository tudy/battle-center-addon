// Package web serves the hub's web view (the Ronin page and its card drawing) before the sign-in guard. The page
// holds no data; the data comes from GET /v1/feed, which stays behind the Bearer token.
package web

import (
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"

	assets "github.com/tudy/tuditek-hub/web"
)

// inline is the one script that stands in the front page itself; every other script is a file.
var inline = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// secured sends a page file with the headers that keep other sites' scripts and frames out (VF7).
func secured(files fs.FS) http.Handler {
	scripts := "script-src 'self'"
	front, err := fs.ReadFile(files, "index.html")
	if err != nil {
		panic(err) // embedded files always exist; a failure here is a build mistake
	}
	for _, m := range inline.FindAllSubmatch(front, -1) {
		sum := sha256.Sum256(m[1])
		scripts += " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	const rest = "default-src 'self'; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; "
	page := rest + "img-src 'self' data: blob:; " + scripts
	// A board's own page runs in a sandboxed frame of /boards/ and is held to this page's rules too, so what
	// contract/boards "Custom pages" allows it must be allowed here.
	board := rest + "img-src 'self' data: blob: https:; script-src 'self' 'unsafe-inline'"
	next := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") { // a folder without a page is never listed (VF19)
			if _, err := fs.Stat(files, strings.TrimPrefix(path.Join("/", r.URL.Path, "index.html"), "/")); err != nil {
				http.NotFound(w, r)
				return
			}
		}
		h := w.Header()
		h.Set("Content-Security-Policy", page)
		if strings.HasPrefix(r.URL.Path, "/boards/") {
			h.Set("Content-Security-Policy", board)
		}
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-cache") // after a hub update the next load is the new page
		next.ServeHTTP(w, r)
	})
}

// Wrap answers GET for the page files itself (the Routines, Inbox, Home and Boards pages live under /routines/, /inbox/, /home/, /boards/ and /pair/; a board page is /boards/{slug}/, which has no dot in it; a share is /share/{id}, served as /share/; a thing is /things/{id}, served as /things/) and passes everything else to next.
func Wrap(next http.Handler) http.Handler {
	sub, err := fs.Sub(assets.Assets, ".")
	if err != nil {
		panic(err) // embedded files always exist; a failure here is a build mistake
	}
	files := secured(sub)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if r.Method == http.MethodGet && strings.HasPrefix(p, "/share/") && !strings.Contains(p[len("/share/"):], ".") {
			// /share/{id} is one page for every id (no dot in it, so share.js and share.css still come from the files): the page reads the id from its path.
			r.URL.Path, r.URL.RawPath = "/share/", ""
			files.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && (p == "/things" || strings.HasPrefix(p, "/things/")) {
			// One page for the list and every thing: an id has no dot in it, a file does. The page reads the id from its path.
			if !strings.Contains(p, ".") {
				r.URL.Path, r.URL.RawPath = "/things/", ""
			}
			files.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && (p == "/" || p == "/index.html" || p == "/cards.js" || p == "/shell.css" || strings.HasPrefix(p, "/ronin/") || strings.HasPrefix(p, "/routines/") || strings.HasPrefix(p, "/inbox/") || strings.HasPrefix(p, "/home/") || p == "/search" || strings.HasPrefix(p, "/search/") || strings.HasPrefix(p, "/pair/") || p == "/boards/" || p == "/boards/index.html" || ((strings.HasPrefix(p, "/boards/") || strings.HasPrefix(p, "/share/")) && (strings.HasSuffix(p, ".css") || strings.HasSuffix(p, ".js")))) {
			files.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(p, "/v1/") {
			w.Header().Set("Cache-Control", "no-store") // messages and receipts stay out of every cache; a call may say otherwise
			w.Header().Set("X-Content-Type-Options", "nosniff")
		}
		next.ServeHTTP(w, r)
	})
}
