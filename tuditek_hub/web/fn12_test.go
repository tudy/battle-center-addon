// FN12: the hub's own pages take the finished look (Utilties docs/mockups/finish-2026-12/README.md); the TV and the watch keep December's.
package web

import (
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"
)

func text(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(Assets, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func file(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// PA7: the base changed from phthalo to Ronin Armor, 27 Dec 2026.
func TestHubPagesTakeArmor(t *testing.T) {
	if !strings.Contains(text(t, "ronin/tokens.css"), "Ronin Armor") {
		t.Error("web/ronin/tokens.css is not the base armor")
	}
	for _, f := range []string{"geist-latin-wght-normal.woff2", "geist-mono-latin-wght-normal.woff2", "OFL-Geist.txt", "big-shoulders-display-latin-500.woff2", "OFL-BigShoulders.txt"} {
		text(t, "ronin/fonts/"+f)
	}
	for _, f := range []string{"geist-latin-wght-normal.woff2", "geist-mono-latin-wght-normal.woff2", "big-shoulders-display-latin-500.woff2"} {
		if !strings.Contains(text(t, "shell.css"), "/ronin/fonts/"+f) {
			t.Errorf("shell.css does not load %s", f)
		}
	}
}

// One sheet draws every button, field and picked mark, so no page can fall behind the others.
func TestEveryPageLoadsTheSharedParts(t *testing.T) {
	for _, p := range []string{"index.html", "routines/index.html", "inbox/index.html", "boards/index.html", "home/index.html", "pair/index.html", "share/index.html", "things/index.html"} {
		s := text(t, p)
		if !strings.Contains(s, `<link rel="stylesheet" href="/shell.css">`) {
			t.Errorf("%s does not load shell.css", p)
		}
		if !strings.Contains(s, `<script src="/ronin/embed.js"></script>`) {
			t.Errorf("%s does not mark itself when it sits inside Utilties", p)
		}
	}
}

func TestNoDecemberMintInTheHubPages(t *testing.T) {
	mint := regexp.MustCompile(`(?i)23, ?184, ?134|#17B886|#3FDDA8;`)
	// green words take accent-text: accent is a fill, 3.6:1 on a panel (tuditek-ronin docs/finish-2026-12.md)
	fill := regexp.MustCompile(`[^-]color: ?var\(--rn-accent\)`)
	err := fs.WalkDir(Assets, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(p, "ronin/") && p != "ronin/nav.js" {
			return err
		}
		if m := mint.FindString(text(t, p)); m != "" {
			t.Errorf("%s still types %s", p, m)
		}
		if fill.MatchString(text(t, p)) {
			t.Errorf("%s writes words in --rn-accent, which is a fill", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTheTVAndTheWatchKeepDecember(t *testing.T) {
	if !strings.Contains(text(t, "ronin/december/tokens.css"), "Phthalo Void alone, as :root") {
		t.Error("web/ronin/december is not December's look")
	}
	for _, f := range []string{"tools/tv/build.mjs", "tools/tv/check.mjs", "tools/tv/icons.mjs", "watch/kit/make.py", "watch/kit/look/look_test.go"} {
		if !strings.Contains(file(t, f), "web/ronin/december") {
			t.Errorf("%s does not read December's copy", f)
		}
	}
	if !strings.Contains(strings.ToUpper(file(t, "watch/kit/source/Look.mc")), "17B886") {
		t.Error("the watch lost December's green")
	}
}
