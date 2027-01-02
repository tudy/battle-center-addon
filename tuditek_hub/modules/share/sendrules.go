package share

import (
	"fmt"
	"math"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The rules of "Send to" (contract/share rules 6 to 9). Pure, as rules.go.

// takes are the kinds of device something can be sent to, in the order of the list.
var takes = []string{"phone", "tablet", "pc", "tv"}

var deviceNames = map[string]string{"phone": "Phone", "tablet": "Wall tablet", "pc": "PC", "tv": "TV"}

// Device is one that can be sent something. Person "" is a device of the house.
type Device struct{ ID, Name, As, Person string }

// What is being sent. Kind is link, text, image, file or torrent (a magnet link); Ext is a file's, without its dot.
type What struct {
	Kind, Ext string
	Size      int64
}

// Home is who asks, and what there is to send to.
type Home struct {
	Me       Caller
	People   int
	Devices  []Device
	Torrents bool // a PC that downloads
	Things   bool // the caller may open Things
}

// Offer is one line of the list.
type Offer struct {
	Target Target `json:"target"`
	Name   string `json:"name"`
}

var (
	paperExts = []string{"png", "jpg", "jpeg", "pdf"}
	onTVExts  = []string{"png", "jpg", "jpeg", "webp", "gif", "mp4", "m4v", "mkv", "mov", "webm"}
)

const maxPaper = 20 << 20 // contract/things rule 4

func (w What) torrent() bool { return w.Kind == "torrent" || w.Kind == "file" && w.Ext == "torrent" }

// fits says whether a kind of device can do something with it.
func fits(as string, w What) bool {
	file := w.Kind == "image" || w.Kind == "file"
	return !w.torrent() && (as != "tv" || file && slices.Contains(onTVExts, w.Ext))
}

// reaches is who may send to whom: your own devices and those of the house; the house reaches a person's only while there
// is one person, and the owner's sign-in reaches all. Never the device that asks.
func reaches(h Home, d Device) bool {
	if d.ID == h.Me.Device {
		return false
	}
	return h.Me.Device == "" || d.Person == "" || d.Person == h.Me.Person || h.Me.Person == "" && h.People <= 1
}

// Targets is rule 8: the list, in the order it is shown.
func Targets(w What, h Home) []Offer {
	out := []Offer{}
	if w.Size > maxFile {
		return out
	}
	if w.torrent() && h.Torrents {
		out = append(out, Offer{Target{Type: "torrent"}, "Torrentz"})
	}
	for _, as := range takes {
		var ds []Device
		for _, d := range h.Devices {
			if d.As == as && reaches(h, d) && fits(as, w) {
				ds = append(ds, d)
			}
		}
		for _, d := range ds {
			name := deviceNames[as]
			if len(ds) > 1 {
				name += " (" + d.Name + ")"
			}
			out = append(out, Offer{Target{Type: "device", Device: d.ID}, name})
		}
	}
	if h.Things && (w.Kind == "image" || w.Kind == "file") && slices.Contains(paperExts, w.Ext) && w.Size <= maxPaper {
		out = append(out, Offer{Target{Type: "thing"}, "A Thing"})
	}
	return append(out, Offer{Target{Type: "hub"}, "To file"})
}

// whatIs is a stored share as the rules see it.
func whatIs(sh Share) What {
	w := What{Kind: sh.Kind}
	if sh.FileName != nil {
		w.Ext = strings.ToLower(strings.TrimPrefix(path.Ext(*sh.FileName), "."))
	}
	if sh.FileSize != nil {
		w.Size = *sh.FileSize
	}
	return w
}

// Magnet is a magnet link as the PC takes it.
type Magnet struct {
	Link, Hash, Name string
	Size             int64
}

const maxMagnet = 2048 // contract/pc, pc.torrent.add

var (
	magnetRe = regexp.MustCompile(`(?i)magnet:\?[^\s<>"]+`)
	btihRe   = regexp.MustCompile(`(?i)^urn:btih:([0-9a-z]{32,40})$`)
	sizeRe   = regexp.MustCompile(`^[1-9][0-9]{0,14}$`)
)

// FindMagnet is rule 6, nil for none. The hash goes first and what is over the length is left out, as contract/pc asks.
func FindMagnet(text string) *Magnet {
	_, query, ok := strings.Cut(magnetRe.FindString(text), "?")
	if !ok {
		return nil
	}
	m := &Magnet{}
	parts := strings.Split(query, "&")
	value := func(p, key string) (string, bool) {
		k, v, _ := strings.Cut(p, "=")
		s, err := url.QueryUnescape(v)
		return s, strings.EqualFold(k, key) && err == nil
	}
	for _, p := range parts {
		if v, ok := value(p, "xt"); ok && m.Hash == "" {
			if x := btihRe.FindStringSubmatch(v); x != nil {
				m.Hash = strings.ToLower(x[1])
			}
		}
		if v, ok := value(p, "dn"); ok && m.Name == "" {
			m.Name = firstRunes(strings.Join(strings.Fields(v), " "), 200)
		}
		if v, ok := value(p, "xl"); ok && sizeRe.MatchString(v) {
			m.Size, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	if m.Hash == "" {
		return nil
	}
	m.Link = "magnet:?xt=urn:btih:" + m.Hash
	for _, p := range parts {
		k, _, _ := strings.Cut(p, "=")
		if p != "" && !strings.EqualFold(k, "xt") && len(m.Link)+1+len(p) <= maxMagnet {
			m.Link += "&" + p
		}
	}
	return m
}

// Receipt is what the words of a receipt say; nil is not found. Price is in cents, days are YYYY-MM-DD.
type Receipt struct {
	Shop     *string `json:"shop"`
	BoughtOn *string `json:"boughtOn"`
	Price    *int64  `json:"price"`
	Warranty *string `json:"warranty"`
}

const months = `(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\.?`

var (
	dayRes = []*regexp.Regexp{
		regexp.MustCompile(`\b(?P<y>20\d\d)-(?P<m>\d\d)-(?P<d>\d\d)\b`),
		regexp.MustCompile(`(?i)\b(?P<d>\d{1,2}) (?P<n>` + months + `),? (?P<y>20\d\d)\b`),
		regexp.MustCompile(`(?i)\b(?P<n>` + months + `) (?P<d>\d{1,2}),? (?P<y>20\d\d)\b`),
		regexp.MustCompile(`\b(?P<a>\d{1,2})[/.](?P<b>\d{1,2})[/.](?P<y>20\d\d)\b`),
	}
	totalRe    = regexp.MustCompile(`(?i)\btotal\b`)
	notTotalRe = regexp.MustCompile(`(?i)\b(sub|items?|savings?|saved|discount|tax|points)\b`)
	moneyRe    = regexp.MustCompile(`\b(\d{1,3}(?:,\d{3})+|\d{1,7})\.(\d\d)\b`)
	lifetimeRe = regexp.MustCompile(`(?i)\blifetime\b[^\n]{0,20}\bwarranty\b|\bwarranty\b[^\n]{0,20}\blifetime\b`)
	lengths    = `(\d{1,2}|one|two|three|five|ten)[ -](year|month)s?\b`
	coversRes  = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b` + lengths + `[^\n]{0,30}\bwarranty\b`),
		regexp.MustCompile(`(?i)\bwarranty\b[^\n\d]{0,30}\b` + lengths),
	}
	spelled = map[string]int{"one": 1, "two": 2, "three": 3, "five": 5, "ten": 10}
)

// ReadReceipt is rule 9. today is the last day a receipt can be from.
func ReadReceipt(words, today string) Receipt {
	words = strings.ReplaceAll(words, "\r", "")
	var r Receipt
	at := math.MaxInt
	for _, s := range shops {
		if i := regexp.MustCompile(`(?i)\b` + s.name + `\b`).FindStringIndex(words); i != nil && i[0] < at {
			at, r.Shop = i[0], &s.name
		}
	}
	at = math.MaxInt
	for _, re := range dayRes {
		for _, i := range re.FindAllStringSubmatchIndex(words, -1) {
			if d := dayOf(re, words, i); d != "" && d <= today && i[0] < at {
				at, r.BoughtOn = i[0], &d
			}
		}
	}
	lines := strings.Split(words, "\n")
	for i, l := range lines {
		if !totalRe.MatchString(l) || notTotalRe.MatchString(l) {
			continue
		}
		found := moneyRe.FindAllStringSubmatch(l, -1)
		if found == nil && i+1 < len(lines) { // the number often stands under its word
			found = moneyRe.FindAllStringSubmatch(lines[i+1], -1)
		}
		if found != nil {
			m := found[len(found)-1]
			if n, err := strconv.ParseInt(strings.ReplaceAll(m[1], ",", "")+m[2], 10, 64); err == nil && n <= 100_000_000 {
				r.Price = &n
			}
		}
	}
	if lifetimeRe.MatchString(words) {
		s := "lifetime"
		r.Warranty = &s
		return r
	}
	for _, re := range coversRes {
		m := re.FindStringSubmatch(words)
		if m == nil || r.BoughtOn == nil || r.Warranty != nil {
			continue
		}
		n, ok := spelled[strings.ToLower(m[1])]
		if !ok {
			n, _ = strconv.Atoi(m[1])
		}
		if strings.EqualFold(m[2], "year") {
			n *= 12
		}
		if n > 0 {
			d := monthsOn(*r.BoughtOn, n)
			r.Warranty = &d
		}
	}
	return r
}

// dayOf is the day a match names, "" when there is no such day or it could be two (3/4/2026).
func dayOf(re *regexp.Regexp, words string, at []int) string {
	part := func(name string) string {
		if i := re.SubexpIndex(name); i >= 0 && at[2*i] >= 0 {
			return words[at[2*i]:at[2*i+1]]
		}
		return ""
	}
	num := func(name string) int { n, _ := strconv.Atoi(part(name)); return n }
	y, m, d := num("y"), num("m"), num("d")
	if n := part("n"); n != "" {
		m = strings.Index("janfebmaraprmayjunjulaugsepoctnovdec", strings.ToLower(n[:3]))/3 + 1
	}
	if a, b := num("a"), num("b"); part("a") != "" {
		switch {
		case a > 12 || a == b:
			d, m = a, b
		case b > 12:
			m, d = a, b
		default:
			return ""
		}
	}
	s := fmt.Sprintf("%04d-%02d-%02d", y, m, d)
	if _, err := time.Parse(time.DateOnly, s); err != nil {
		return ""
	}
	return s
}

// monthsOn is the same day n months on, or the last of a shorter month.
func monthsOn(day string, n int) string {
	t, _ := time.Parse(time.DateOnly, day)
	last := time.Date(t.Year(), t.Month()+time.Month(n)+1, 0, 0, 0, 0, 0, time.UTC)
	return last.AddDate(0, 0, min(t.Day(), last.Day())-last.Day()).Format(time.DateOnly)
}
