package boards

import (
	"embed"
	"regexp"
)

// pages holds every boards/{slug}/page.html, so the hub serves reviewed files from its own binary.
//
//go:embed */page.html imported/*/page.html
var pages embed.FS

var validSlug = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

// Page returns the custom page of the board with slug, if the repository has one: boards/{slug}/page.html,
// or boards/imported/{slug}/page.html for the trackers moved in by BD6.
func Page(slug string) ([]byte, bool) {
	if !validSlug.MatchString(slug) {
		return nil, false
	}
	for _, name := range []string{slug + "/page.html", "imported/" + slug + "/page.html"} {
		if b, err := pages.ReadFile(name); err == nil {
			return b, true
		}
	}
	return nil, false
}
