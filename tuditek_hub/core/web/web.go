// Package web serves the hub's web view (the Ronin page and its card drawing) before the sign-in guard. The page
// holds no data; the data comes from GET /v1/feed, which stays behind the Bearer token.
package web

import (
	"io/fs"
	"net/http"
	"strings"

	assets "github.com/tudy/tuditek-hub/web"
)

// Wrap answers GET for the page files itself (the Routines, Inbox, Home and Boards pages live under /routines/, /inbox/, /home/, /boards/ and /pair/; a board page is /boards/{slug}/, which has no dot in it) and passes everything else to next.
func Wrap(next http.Handler) http.Handler {
	sub, err := fs.Sub(assets.Assets, ".")
	if err != nil {
		panic(err) // embedded files always exist; a failure here is a build mistake
	}
	files := http.FileServerFS(sub)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if r.Method == http.MethodGet && (p == "/" || p == "/index.html" || p == "/cards.js" || strings.HasPrefix(p, "/ronin/") || strings.HasPrefix(p, "/routines/") || strings.HasPrefix(p, "/inbox/") || strings.HasPrefix(p, "/home/") || strings.HasPrefix(p, "/search/") || strings.HasPrefix(p, "/pair/") || p == "/boards/" || p == "/boards/index.html" || (strings.HasPrefix(p, "/boards/") && (strings.HasSuffix(p, ".css") || strings.HasSuffix(p, ".js")))) {
			files.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
