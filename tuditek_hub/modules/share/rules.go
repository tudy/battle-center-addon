package share

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Rules of contract/share/README.md, "Rules". Pure: no store, no clock. "" stands for null.

// Target is where a share goes: a task, a note, a board ("wishlist" or "packages"), a device, a thing, the PC's Torrentz
// ("torrent"), or nowhere yet ("hub").
type Target struct {
	Type   string `json:"type"`
	Board  string `json:"board,omitempty"`
	Device string `json:"device,omitempty"`
	Thing  string `json:"thing,omitempty"`
}

// Suggestion is the reason and the fields for filing a share (contract: shares.suggestion).
type Suggestion struct {
	Target Target         `json:"target"`
	Fields map[string]any `json:"fields"`
	Why    string         `json:"why"`
}

// Input is what the sender gave: the kind (link, text, image or file) and the parts of the share.
type Input struct {
	Kind     string
	Text     string
	Subject  string
	URL      string
	FileName string
}

var linkRe = regexp.MustCompile(`(?i)https?://[^\s<>"]+`)

// ExtractURL returns the first http or https link in text, without closing punctuation, or "".
func ExtractURL(text string) string {
	return strings.TrimRight(linkRe.FindString(text), `).,;:!?'"`)
}

func dropParam(k string) bool {
	k = strings.ToLower(k)
	switch k {
	case "fbclid", "gclid", "igshid", "mc_eid", "si", "ref", "ref_", "tag":
		return true
	}
	return strings.HasPrefix(k, "utm_")
}

var (
	asinRe     = regexp.MustCompile(`/(?:dp|gp/product)/([A-Z0-9]{10})`)
	amazonHost = regexp.MustCompile(`^(www\.)?amazon\.(ca|com)$`)
)

// CleanURL drops tracking parameters and shortens an Amazon product to /dp/{ASIN}. Not a link: "".
func CleanURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	u.Host = strings.ToLower(u.Host)
	if u.RawQuery != "" {
		var keep []string
		for _, p := range strings.Split(u.RawQuery, "&") {
			k, _, _ := strings.Cut(p, "=")
			if key, err := url.QueryUnescape(k); err == nil && dropParam(key) {
				continue
			}
			keep = append(keep, p)
		}
		u.RawQuery = strings.Join(keep, "&")
	}
	if amazonHost.MatchString(u.Hostname()) {
		if m := asinRe.FindStringSubmatch(u.Path); m != nil {
			return "https://" + u.Hostname() + "/dp/" + m[1]
		}
	}
	return u.String()
}

// hostIs is the domain itself or a subdomain of it, never a look-alike.
func hostIs(host, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

// Track is a tracking number and its carrier. Number is "" for an Amazon order page.
type Track struct{ Carrier, Number string }

var trackLinks = []struct {
	carrier, domain string
	re              *regexp.Regexp
}{
	{"ups", "ups.com", regexp.MustCompile(`(?i)[?&]tracknum=([A-Z0-9]+)`)},
	{"canadapost", "canadapost-postescanada.ca", regexp.MustCompile(`(?i)track-reperage.*?details/([A-Z0-9]+)`)},
	{"fedex", "fedex.com", regexp.MustCompile(`(?i)[?&]trknbr=([0-9]+)`)},
	{"purolator", "purolator.com", regexp.MustCompile(`(?i)[?&]pin=([A-Z0-9]+)`)},
	{"usps", "usps.com", regexp.MustCompile(`(?i)[?&]tLabels=([0-9]+)`)},
	{"amazon", "amazon.ca", regexp.MustCompile(`/(?:progress-tracker|ship-track)\b`)},
	{"amazon", "amazon.com", regexp.MustCompile(`/(?:progress-tracker|ship-track)\b`)},
}

var trackNumbers = []struct {
	carrier string
	re      *regexp.Regexp
}{
	{"ups", regexp.MustCompile(`\b1Z[0-9A-Z]{16}\b`)},
	{"amazon", regexp.MustCompile(`\bTBA\d{12}\b`)},
	{"canadapost", regexp.MustCompile(`\b[A-Z]{2}\d{9}CA\b`)},
	{"usps", regexp.MustCompile(`\b9[2-5]\d{20}\b`)},
}

// Tracking finds a carrier link in the cleaned url, else a tracking number in the text.
func Tracking(text, cleaned string) Track {
	if cleaned != "" {
		u, _ := url.Parse(cleaned)
		for _, t := range trackLinks {
			if !hostIs(u.Hostname(), t.domain) {
				continue
			}
			if m := t.re.FindStringSubmatch(cleaned); m != nil {
				num := ""
				if len(m) > 1 {
					num = m[1]
				}
				return Track{t.carrier, num}
			}
		}
	}
	upper := strings.ToUpper(text)
	for _, t := range trackNumbers {
		if m := t.re.FindString(upper); m != "" {
			return Track{t.carrier, m}
		}
	}
	return Track{}
}

var shops = []struct {
	name, domain string
	re           *regexp.Regexp
}{
	{"Amazon", "amazon.ca", regexp.MustCompile(`/dp/[A-Z0-9]{10}`)},
	{"Amazon", "amazon.com", regexp.MustCompile(`/dp/[A-Z0-9]{10}`)},
	{"Best Buy", "bestbuy.ca", regexp.MustCompile(`/product/`)},
	{"Canadian Tire", "canadiantire.ca", regexp.MustCompile(`/pdp/`)},
	{"IKEA", "ikea.com", regexp.MustCompile(`/p/`)},
	{"Walmart", "walmart.ca", regexp.MustCompile(`/ip/`)},
	{"Costco", "costco.ca", regexp.MustCompile(`\.product\.\d+\.html`)},
	{"Etsy", "etsy.com", regexp.MustCompile(`/listing/\d+`)},
	{"eBay", "ebay.ca", regexp.MustCompile(`/itm/`)},
	{"eBay", "ebay.com", regexp.MustCompile(`/itm/`)},
	{"Apple", "apple.com", regexp.MustCompile(`/shop/(?:buy|product)`)},
	{"Home Depot", "homedepot.ca", regexp.MustCompile(`/product/`)},
	{"Newegg", "newegg.ca", regexp.MustCompile(`/p/`)},
	{"Memory Express", "memoryexpress.com", regexp.MustCompile(`/Products/`)},
}

// Shop names the shop of a cleaned product link, or "" for none (a shop's home page is just a link).
func Shop(cleaned string) string {
	if cleaned == "" {
		return ""
	}
	u, err := url.Parse(cleaned)
	if err != nil {
		return ""
	}
	for _, s := range shops {
		if hostIs(u.Hostname(), s.domain) && s.re.MatchString(u.Path) {
			return s.name
		}
	}
	return ""
}

func nilIf(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func firstRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// Route is the suggestion for a share. boards lists the boards the owner has, by lower-cased name.
func Route(s Input, boards []string) Suggestion {
	file := s.Kind == "image" || s.Kind == "file"
	if m := FindMagnet(s.Text + " " + s.URL); m != nil && !file {
		var size any
		if m.Size > 0 {
			size = m.Size
		}
		return Suggestion{Target{Type: "torrent"}, map[string]any{"name": nilIf(m.Name), "size": size}, "a torrent"}
	}
	if s.Kind == "file" && strings.HasSuffix(strings.ToLower(s.FileName), ".torrent") {
		return Suggestion{Target{Type: "torrent"}, map[string]any{"name": s.FileName, "size": nil}, "a torrent"}
	}
	raw := s.URL
	if raw == "" {
		raw = ExtractURL(s.Text)
	}
	cleaned := CleanURL(raw)
	rest := strings.TrimSpace(s.Text)
	if raw != "" {
		rest = strings.TrimSpace(strings.Replace(s.Text, raw, "", 1))
	}
	if rest == "" {
		rest = strings.TrimSpace(s.Subject)
	}
	board := func(name string, fields map[string]any, why string) Suggestion {
		if slices.Contains(boards, name) {
			return Suggestion{Target{Type: "board", Board: name}, fields, why}
		}
		return Suggestion{Target{Type: "note"}, fields, why + "; no " + name + " board yet"}
	}

	if t := Tracking(s.Text, cleaned); t.Carrier != "" {
		return board("packages", map[string]any{"tracking": nilIf(t.Number), "carrier": t.Carrier, "link": nilIf(cleaned)},
			"tracking number ("+t.Carrier+")")
	}
	if sh := Shop(cleaned); sh != "" {
		return board("wishlist", map[string]any{"name": nilIf(rest), "link": nilIf(cleaned), "shop": sh}, "shop link ("+sh+")")
	}
	if file {
		title := strings.TrimSpace(s.Subject)
		if title == "" {
			title = s.FileName
		}
		return Suggestion{Target{Type: "note"}, map[string]any{"title": title, "file": nilIf(s.FileName)}, "a file"}
	}
	if cleaned != "" {
		title := rest
		if title == "" {
			u, _ := url.Parse(cleaned)
			title = u.Hostname()
		}
		return Suggestion{Target{Type: "note"}, map[string]any{"title": title, "link": cleaned}, "a link"}
	}
	text := strings.TrimSpace(s.Text)
	if !strings.Contains(text, "\n") && utf8.RuneCountInString(text) <= 120 {
		return Suggestion{Target{Type: "task"}, map[string]any{"title": text}, "short text"}
	}
	first := strings.SplitN(text, "\n", 2)[0]
	return Suggestion{Target{Type: "note"}, map[string]any{"title": firstRunes(first, 80), "text": text}, "long text"}
}
