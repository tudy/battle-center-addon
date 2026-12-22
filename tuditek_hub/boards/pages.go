package boards

import (
	"embed"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// pages holds every boards/{slug}/page.html, so the hub serves reviewed files from its own binary.
//
//go:embed */page.html imported/*/page.html
var pages embed.FS

var validSlug = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

// Page returns the custom page of the board with slug. A private copy in the folder named by HUB_PAGES_DIR
// (the add-on's share folder, {dir}/{slug}/page.html) wins, so an owner's own pages stay out of the public copy.
// Otherwise it returns the embedded page: boards/{slug}/page.html, or boards/imported/{slug}/page.html for the trackers moved in by BD6.
func Page(slug string) ([]byte, bool) {
	if !validSlug.MatchString(slug) {
		return nil, false
	}
	if dir := os.Getenv("HUB_PAGES_DIR"); dir != "" {
		if b, err := os.ReadFile(filepath.Join(dir, slug, "page.html")); err == nil {
			return b, true
		}
	}
	for _, name := range []string{slug + "/page.html", "imported/" + slug + "/page.html"} {
		if b, err := pages.ReadFile(name); err == nil {
			return b, true
		}
	}
	return nil, false
}

// PageDate is when the private copy of slug's page was last saved. An embedded page has no date of its own: false.
func PageDate(slug string) (time.Time, bool) {
	dir := os.Getenv("HUB_PAGES_DIR")
	if dir == "" || !validSlug.MatchString(slug) {
		return time.Time{}, false
	}
	fi, err := os.Stat(filepath.Join(dir, slug, "page.html"))
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}
