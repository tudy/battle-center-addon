package boards

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A private page in HUB_PAGES_DIR is served instead of the embedded one.
func TestPrivatePageOverridesEmbedded(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "wishlist-page"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "wishlist-page", "page.html"), []byte("PRIVATE"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUB_PAGES_DIR", dir)
	b, ok := Page("wishlist-page")
	if !ok || string(b) != "PRIVATE" {
		t.Fatalf("want the private page, got ok=%v %q", ok, b)
	}
}

// With no private copy, the embedded page is served; an unknown slug is not found.
func TestEmbeddedPageWhenNoPrivateCopy(t *testing.T) {
	t.Setenv("HUB_PAGES_DIR", t.TempDir())
	if _, ok := Page("wishlist-page"); !ok {
		t.Fatal("want the embedded page when no private copy exists")
	}
	if _, ok := Page("no-such-board"); ok {
		t.Fatal("want no page for an unknown slug")
	}
}

// A slug with a path in it never reaches the folder.
func TestSlugCannotEscapeFolder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HUB_PAGES_DIR", dir)
	if _, ok := Page("../secret"); ok || strings.Contains(dir, "..") {
		t.Fatal("a path slug must be refused")
	}
}
