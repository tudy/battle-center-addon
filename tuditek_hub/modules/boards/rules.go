// Package boards holds the boards rules: contract/boards/README.md, rules 1 to 11, and the templates table.
// Pure Go: no store, no HTTP. contract/boards/cases.json is the test (rules_test.go).
package boards

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits (README "Limits").
const (
	MaxColumns   = 50
	MaxRows      = 5000
	MaxTextChars = 2000
)

// Column is a board column. Choices is set for `choice`, Currency (ISO code) for `money`.
type Column struct {
	ID       string   `json:"id,omitempty"`
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Choices  []string `json:"choices,omitempty"`
	Currency string   `json:"currency,omitempty"`
}

// Row is a board row. Cells map a column id to its value (rule 4); Key is the refresh script's key, nil otherwise.
type Row struct {
	ID        string         `json:"id"`
	Key       *string        `json:"key"`
	Order     float64        `json:"order"`
	Source    string         `json:"source"`
	Untrusted bool           `json:"untrusted"`
	Cells     map[string]any `json:"cells"`
}

// Refresh is a board's refresh script and how often it runs.
type Refresh struct {
	Script       string `json:"script"`
	EveryMinutes int    `json:"everyMinutes"`
}

// Board is the part of a board the rules read.
type Board struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Refresh *Refresh `json:"refresh"`
}

// Status is the board_status row. Times are epoch milliseconds; 0 stands for null.
type Status struct {
	LastRunAt int64  `json:"lastRunAt"`
	LastOkAt  int64  `json:"lastOkAt"`
	Running   bool   `json:"running"`
	OK        bool   `json:"ok"`
	Detail    string `json:"detail"`
	Added     int    `json:"added"`
	Updated   int    `json:"updated"`
	Removed   int    `json:"removed"`
}

// Template is a fixed list of columns and a view (README "Templates").
type Template struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	View    string   `json:"view"`
	GroupBy *string  `json:"groupBy"`
	Columns []Column `json:"columns"`
}

// Templates is the templates table. Its names are exact: contract/share files into them.
var Templates = []Template{
	{ID: "blank", Name: "Board", View: "table", Columns: []Column{
		{Name: "Name", Type: "text"}}},
	{ID: "shopping", Name: "Shopping list", View: "list", Columns: []Column{
		{Name: "Item", Type: "text"}, {Name: "Qty", Type: "number"}, {Name: "Got", Type: "check"}}},
	{ID: "wishlist", Name: "Wishlist", View: "table", Columns: []Column{
		{Name: "Name", Type: "text"}, {Name: "Price", Type: "money", Currency: "CAD"},
		{Name: "Shop", Type: "text"}, {Name: "Link", Type: "link"}, {Name: "Got", Type: "check"}}},
	{ID: "packages", Name: "Packages", View: "kanban", GroupBy: strPtr("Status"), Columns: []Column{
		{Name: "Order", Type: "text"}, {Name: "Shop", Type: "text"},
		{Name: "Carrier", Type: "choice", Choices: []string{"Canada Post", "UPS", "FedEx", "Purolator", "USPS", "Amazon", "Other"}},
		{Name: "Tracking", Type: "text"},
		{Name: "Status", Type: "choice", Choices: []string{"Ordered", "In transit", "Out for delivery", "Delivered", "Picked up", "Returned"}},
		{Name: "Ordered", Type: "date"}, {Name: "Delivered", Type: "date"},
		{Name: "Price", Type: "money", Currency: "CAD"}, {Name: "Link", Type: "link"}}},
	{ID: "guests", Name: "Guest list", View: "kanban", GroupBy: strPtr("Coming"), Columns: []Column{
		{Name: "Name", Type: "text"},
		{Name: "Coming", Type: "choice", Choices: []string{"Not asked", "Maybe", "Yes", "No"}},
		{Name: "Plus one", Type: "check"}, {Name: "Note", Type: "text"}}},
}

var slugRun = regexp.MustCompile(`[^a-z0-9]+`)

func strPtr(s string) *string { return &s }

// Rule 1: SlugOf turns a board name into a unique slug.
func SlugOf(name string, taken []string) string {
	s := strings.ToLower(foldAccents(name))
	s = slugRun.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 40 {
		s = s[:40]
	}
	s = strings.TrimRight(s, "-")
	if s == "" {
		s = "board"
	}
	if !contains(taken, s) {
		return s
	}
	for n := 2; ; n++ {
		if c := fmt.Sprintf("%s-%d", s, n); !contains(taken, c) {
			return c
		}
	}
}

// shortcut: Latin-1 letters only (no Unicode normalisation library in go.mod), so a name with
// other accents keeps them and slugs to dashes; upgrade to golang.org/x/text/unicode/norm if one needs it.
var accentFold = strings.NewReplacer(
	"à", "a", "á", "a", "â", "a", "ã", "a", "ä", "a", "å", "a", "ç", "c",
	"è", "e", "é", "e", "ê", "e", "ë", "e", "ì", "i", "í", "i", "î", "i", "ï", "i",
	"ñ", "n", "ò", "o", "ó", "o", "ô", "o", "õ", "o", "ö", "o", "ù", "u", "ú", "u",
	"û", "u", "ü", "u", "ý", "y", "ÿ", "y",
	"À", "A", "Á", "A", "Â", "A", "Ã", "A", "Ä", "A", "Å", "A", "Ç", "C",
	"È", "E", "É", "E", "Ê", "E", "Ë", "E", "Ì", "I", "Í", "I", "Î", "I", "Ï", "I",
	"Ñ", "N", "Ò", "O", "Ó", "O", "Ô", "O", "Õ", "O", "Ö", "O", "Ù", "U", "Ú", "U",
	"Û", "U", "Ü", "U", "Ý", "Y",
)

func foldAccents(s string) string { return accentFold.Replace(s) }

// Rule 2: SplitPaste reads a pasted block. Cells are trimmed and padded; Names are the column names.
type Paste struct {
	Format string     `json:"format"`
	Header bool       `json:"header"`
	Names  []string   `json:"names"`
	Cells  [][]string `json:"cells"`
}

var (
	sepLine  = regexp.MustCompile(`^[\s|:-]+$`)
	listMark = regexp.MustCompile(`^([-*•]\s+|\d+[.)]\s+)`)
	boxMark  = regexp.MustCompile(`^\[([ xX])\]\s*`)
	boxed    = regexp.MustCompile(`^\[[ xX]\]`)
	lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")
)

func SplitPaste(text string) Paste {
	lines := strings.Split(lineEnds.Replace(text), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	first := ""
	if len(lines) > 0 {
		first = lines[0]
	}
	switch {
	case strings.Contains(first, "\t"):
		rows := make([][]string, 0, len(lines))
		for _, l := range lines {
			rows = append(rows, strings.Split(l, "\t"))
		}
		return tabular("tsv", rows)
	case strings.HasPrefix(strings.TrimSpace(first), "|"):
		var rows [][]string
		for _, l := range lines {
			if sepLine.MatchString(l) {
				continue
			}
			c := strings.Split(strings.TrimSpace(l), "|")
			if strings.TrimSpace(c[0]) == "" {
				c = c[1:]
			}
			if len(c) > 0 && strings.TrimSpace(c[len(c)-1]) == "" {
				c = c[:len(c)-1]
			}
			rows = append(rows, c)
		}
		return tabular("markdown", rows)
	case strings.Contains(first, ","):
		return tabular("csv", csvRows(strings.Join(lines, "\n")))
	}
	// A plain list: one cell per line, bullets and numbers removed, a checklist gets a Done column.
	var items []string
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			items = append(items, listMark.ReplaceAllString(t, ""))
		}
	}
	isBoxed := false
	for _, t := range items {
		if boxed.MatchString(t) {
			isBoxed = true
		}
	}
	cells := make([][]string, 0, len(items))
	for _, t := range items {
		if !isBoxed {
			cells = append(cells, []string{strings.TrimSpace(t)})
			continue
		}
		if m := boxMark.FindStringSubmatch(t); m != nil {
			mark := "yes"
			if m[1] == " " {
				mark = ""
			}
			cells = append(cells, []string{mark, strings.TrimSpace(t[len(m[0]):])})
		} else {
			cells = append(cells, []string{"", strings.TrimSpace(t)})
		}
	}
	names := []string{"Item"}
	if isBoxed {
		names = []string{"Done", "Item"}
	}
	return Paste{Format: "list", Header: false, Names: names, Cells: cells}
}

// tabular trims and pads the rows, then decides whether the first row is a header (rule 2).
func tabular(format string, rows [][]string) Paste {
	width := 0
	for _, r := range rows {
		if len(r) > width {
			width = len(r)
		}
	}
	cells := make([][]string, len(rows))
	for i, r := range rows {
		row := make([]string, width)
		for j := 0; j < width && j < len(r); j++ {
			row[j] = strings.TrimSpace(r[j])
		}
		cells[i] = row
	}
	if len(cells) == 0 {
		return Paste{Format: format, Names: []string{}, Cells: cells}
	}
	top := cells[0]
	seen := map[string]bool{}
	header := len(cells) >= 2
	for _, c := range top {
		if c == "" {
			header = false
		}
		seen[strings.ToLower(c)] = true
		for _, t := range []string{"number", "money", "date", "link"} {
			if _, err := ParseCell(t, c, Column{}); err == nil {
				header = false
			}
		}
	}
	if len(seen) != len(top) {
		header = false
	}
	names := make([]string, width)
	for i := range names {
		if header {
			names[i] = top[i]
		} else {
			names[i] = fmt.Sprintf("Column %d", i+1)
		}
	}
	if header {
		cells = cells[1:]
	}
	return Paste{Format: format, Header: header, Names: names, Cells: cells}
}

// csvRows reads RFC 4180 CSV: quotes, doubled quotes, commas and line breaks inside quotes.
func csvRows(text string) [][]string {
	var rows [][]string
	var row []string
	var cell []byte
	q := false
	for i := 0; i < len(text); i++ {
		ch := text[i]
		switch {
		case q && ch == '"' && i+1 < len(text) && text[i+1] == '"':
			cell = append(cell, '"')
			i++
		case q && ch == '"':
			q = false
		case q:
			cell = append(cell, ch)
		case ch == '"':
			q = true
		case ch == ',':
			row = append(row, string(cell))
			cell = cell[:0]
		case ch == '\n':
			row = append(row, string(cell))
			rows = append(rows, row)
			row, cell = nil, cell[:0]
		default:
			cell = append(cell, ch)
		}
	}
	row = append(row, string(cell))
	return append(rows, row)
}

// Rule 3: GuessType picks a column's type from its cells (without the header).
type Guess struct {
	Type    string
	Choices []string
}

var (
	trueWords  = []string{"yes", "y", "true", "x", "✓", "✔", "done"}
	falseWords = []string{"no", "n", "false"}
	signRe     = regexp.MustCompile(`(?i)^(?:(ca\$|c\$|us\$|\$|€|£|cad|usd|eur|gbp)\s*)?(-?[\d,.]+)(?:\s*(ca\$|c\$|us\$|\$|€|£|cad|usd|eur|gbp))?$`)
)

func GuessType(values []string) Guess {
	var v []string
	for _, x := range values {
		if t := strings.TrimSpace(x); t != "" {
			v = append(v, t)
		}
	}
	if len(v) == 0 {
		return Guess{Type: "text"}
	}
	all := func(t string) bool {
		for _, x := range v {
			if _, err := ParseCell(t, x, Column{}); err != nil {
				return false
			}
		}
		return true
	}
	allCheck := true
	for _, x := range v {
		l := strings.ToLower(x)
		if !contains(trueWords, l) && !contains(falseWords, l) {
			allCheck = false
		}
	}
	if allCheck {
		return Guess{Type: "check"}
	}
	if all("money") {
		for _, x := range v {
			if m := signRe.FindStringSubmatch(x); m != nil && (m[1] != "" || m[3] != "") {
				return Guess{Type: "money"}
			}
		}
	}
	for _, t := range []string{"number", "date", "link"} {
		if all(t) {
			return Guess{Type: t}
		}
	}
	var distinct []string
	for _, x := range v {
		if !containsFold(distinct, x) {
			distinct = append(distinct, x)
		}
	}
	if len(v) >= 4 && len(distinct) <= 6 && len(distinct)*2 <= len(v) {
		return Guess{Type: "choice", Choices: distinct}
	}
	return Guess{Type: "text"}
}

// Rule 4: ParseCell turns raw text into a stored value. Empty is nil for every type; errors name the fault.
var (
	numRe      = regexp.MustCompile(`^-?(\d{1,3}(,\d{3})+|\d+)(\.\d+)?$`)
	spaceRe    = regexp.MustCompile(`\s`)
	httpRe     = regexp.MustCompile(`(?i)^https?://\S+$`)
	wwwRe      = regexp.MustCompile(`(?i)^www\.\S+$`)
	dateISO    = regexp.MustCompile(`^(\d{4})[-/](\d{1,2})[-/](\d{1,2})$`)
	dateDMY    = regexp.MustCompile(`(?i)^(\d{1,2}) ([a-z]+) (\d{4})$`)
	dateMDY    = regexp.MustCompile(`(?i)^([a-z]+) (\d{1,2}),? (\d{4})$`)
	dateSlash  = regexp.MustCompile(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	currencyOf = map[string]string{"ca$": "CAD", "c$": "CAD", "$": "CAD", "cad": "CAD", "us$": "USD", "usd": "USD",
		"€": "EUR", "eur": "EUR", "£": "GBP", "gbp": "GBP"}
	prefixOf   = map[string]string{"CAD": "$", "USD": "US$", "EUR": "€", "GBP": "£"}
	monthNames = []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
)

func ParseCell(typ string, raw any, col Column) (any, error) {
	if raw == nil {
		return nil, nil
	}
	switch typ {
	case "number":
		if f, ok := asFloat(raw); ok {
			return f, nil
		}
	case "money":
		if f, ok := asFloat(raw); ok && f == math.Trunc(f) {
			return int64(f), nil
		}
	case "check":
		if b, ok := raw.(bool); ok {
			return b, nil
		}
	}
	s := strings.TrimSpace(rawString(raw))
	if s == "" {
		return nil, nil
	}
	switch typ {
	case "text":
		if utf8.RuneCountInString(s) > MaxTextChars {
			return nil, errors.New("too long")
		}
		return s, nil
	case "number":
		n := strings.TrimSuffix(s, "%")
		if !numRe.MatchString(n) {
			return nil, errors.New("not a number")
		}
		f, _ := strconv.ParseFloat(strings.ReplaceAll(n, ",", ""), 64)
		return f, nil
	case "money":
		m := signRe.FindStringSubmatch(s)
		if m == nil || (m[1] != "" && m[3] != "") || !numRe.MatchString(m[2]) {
			return nil, errors.New("not money")
		}
		if i := strings.IndexByte(m[2], '.'); i >= 0 && len(m[2])-i-1 > 2 {
			return nil, errors.New("more than two decimals")
		}
		code := m[1]
		if code == "" {
			code = m[3]
		}
		if code != "" && col.Currency != "" && currencyOf[strings.ToLower(code)] != col.Currency {
			return nil, errors.New("different currency")
		}
		f, _ := strconv.ParseFloat(strings.ReplaceAll(m[2], ",", ""), 64)
		return int64(math.Round(f * 100)), nil
	case "date":
		d := parseDate(s)
		if d == "" {
			return nil, errors.New("not a date")
		}
		return d, nil
	case "link":
		if spaceRe.MatchString(s) {
			return nil, errors.New("not a link")
		}
		if httpRe.MatchString(s) {
			return s, nil
		}
		if wwwRe.MatchString(s) {
			return "https://" + s, nil
		}
		return nil, errors.New("not a link")
	case "choice":
		for _, c := range col.Choices {
			if strings.EqualFold(c, s) {
				return c, nil
			}
		}
		return nil, errors.New("not one of the choices")
	case "check":
		l := strings.ToLower(s)
		if contains(trueWords, l) {
			return true, nil
		}
		if contains(falseWords, l) {
			return false, nil
		}
		return nil, errors.New("not yes or no")
	}
	return nil, errors.New("unknown type")
}

// parseDate reads the five forms of rule 4 and returns "YYYY-MM-DD", or "" when none fits.
func parseDate(s string) string {
	if m := dateISO.FindStringSubmatch(s); m != nil {
		return ymd(atoi(m[1]), atoi(m[2]), atoi(m[3]))
	}
	if m := dateDMY.FindStringSubmatch(s); m != nil {
		return ymd(atoi(m[3]), monthOf(m[2]), atoi(m[1]))
	}
	if m := dateMDY.FindStringSubmatch(s); m != nil {
		return ymd(atoi(m[3]), monthOf(m[1]), atoi(m[2]))
	}
	if m := dateSlash.FindStringSubmatch(s); m != nil {
		a, b := atoi(m[1]), atoi(m[2])
		if a > 12 {
			return ymd(atoi(m[3]), b, a)
		}
		return ymd(atoi(m[3]), a, b)
	}
	return ""
}

func ymd(y, m, d int) string {
	if m < 1 || m > 12 {
		return ""
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != m || t.Day() != d {
		return ""
	}
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d)
}

// monthOf reads an English month name or its first three letters; 0 when none.
func monthOf(s string) int {
	l := strings.ToLower(s)
	if len(l) > 3 {
		l = l[:3]
	}
	for i, m := range monthNames {
		if strings.ToLower(m) == l {
			return i + 1
		}
	}
	return 0
}

// Rule 5: ShowCell is the text a screen shows for a stored value. today is "YYYY-MM-DD".
func ShowCell(typ string, value any, col Column, today string) string {
	if value == nil {
		return ""
	}
	switch typ {
	case "number":
		f, _ := asFloat(value)
		sign := ""
		if f < 0 {
			sign = "-"
		}
		whole, dec, _ := strings.Cut(strconv.FormatFloat(math.Abs(f), 'f', -1, 64), ".")
		if dec != "" {
			dec = "." + dec
		}
		return sign + group(whole) + dec
	case "money":
		cur := col.Currency
		if cur == "" {
			cur = "CAD"
		}
		pre, ok := prefixOf[cur]
		if !ok {
			pre = cur + " "
		}
		f, _ := asFloat(value)
		cents := int64(f)
		sign := ""
		if cents < 0 {
			sign, cents = "-", -cents
		}
		return sign + pre + group(strconv.FormatInt(cents/100, 10)) + fmt.Sprintf(".%02d", cents%100)
	case "date":
		p := strings.Split(rawString(value), "-")
		if len(p) != 3 {
			return rawString(value)
		}
		md := fmt.Sprintf("%s %d", monthNames[atoi(p[1])-1], atoi(p[2]))
		if atoi(p[0]) == atoi(today[:4]) {
			return md
		}
		return md + ", " + p[0]
	case "check":
		if b, _ := value.(bool); b {
			return "✓"
		}
		return ""
	}
	return rawString(value)
}

// group puts commas every three digits: 1299 -> 1,299.
func group(digits string) string {
	var b strings.Builder
	n := len(digits)
	for i := 0; i < n; i++ {
		if i > 0 && (n-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteByte(digits[i])
	}
	return b.String()
}

// Rule 6: SortRows orders rows by a column; empty cells last in both directions; no column means row order.
func SortRows(rows []Row, col *Column, dir string) []Row {
	byOrder := append([]Row(nil), rows...)
	sort.SliceStable(byOrder, func(i, j int) bool { return byOrder[i].Order < byOrder[j].Order })
	if col == nil {
		return byOrder
	}
	var full, none []Row
	for _, r := range byOrder {
		if r.Cells[col.ID] == nil {
			none = append(none, r)
		} else {
			full = append(full, r)
		}
	}
	sign := 1.0
	if dir == "desc" {
		sign = -1
	}
	sort.SliceStable(full, func(i, j int) bool {
		c := sign * cmpCells(col, full[i].Cells[col.ID], full[j].Cells[col.ID])
		if c != 0 {
			return c < 0
		}
		return full[i].Order < full[j].Order
	})
	return append(full, none...)
}

func cmpCells(col *Column, a, b any) float64 {
	switch col.Type {
	case "choice":
		return float64(indexOf(col.Choices, rawString(a)) - indexOf(col.Choices, rawString(b)))
	case "number", "money":
		fa, _ := asFloat(a)
		fb, _ := asFloat(b)
		return fa - fb
	case "check":
		return boolNum(a) - boolNum(b)
	case "date":
		return cmpString(rawString(a), rawString(b))
	}
	return cmpString(strings.ToLower(rawString(a)), strings.ToLower(rawString(b)))
}

func cmpString(x, y string) float64 {
	switch {
	case x < y:
		return -1
	case x > y:
		return 1
	}
	return 0
}

// Rule 7: GroupRows makes kanban lanes: one per choice in order, then "None" only when it has rows.
type Lane struct {
	Lane string
	Rows []Row
}

func GroupRows(rows []Row, col Column) []Lane {
	var lanes []Lane
	for _, c := range col.Choices {
		lane := Lane{Lane: c, Rows: []Row{}}
		for _, r := range rows {
			if s, ok := r.Cells[col.ID].(string); ok && s == c {
				lane.Rows = append(lane.Rows, r)
			}
		}
		lanes = append(lanes, lane)
	}
	none := []Row{}
	for _, r := range rows {
		if s, ok := r.Cells[col.ID].(string); !ok || !contains(col.Choices, s) {
			none = append(none, r)
		}
	}
	if len(none) > 0 {
		lanes = append(lanes, Lane{Lane: "None", Rows: none})
	}
	return lanes
}

// MoveToLane sets a card's cell to its new lane; "None" clears it (rule 7). Returns a copy.
func MoveToLane(r Row, col Column, lane string) Row {
	cells := make(map[string]any, len(r.Cells)+1)
	for k, v := range r.Cells {
		cells[k] = v
	}
	if lane == "None" {
		cells[col.ID] = nil
	} else {
		cells[col.ID] = lane
	}
	r.Cells = cells
	return r
}

// Rule 8: RefreshDue reports whether a refresh should run now (a run already going is never due).
func RefreshDue(b Board, s *Status, now int64) bool {
	if b.Refresh == nil || (s != nil && s.Running) {
		return false
	}
	if s == nil || s.LastRunAt == 0 {
		return true
	}
	return now-s.LastRunAt >= int64(b.Refresh.EveryMinutes)*60000
}

// Rule 9: RefreshState is what the board shows about its refresh.
func RefreshState(b Board, s *Status, now int64) string {
	switch {
	case b.Refresh == nil:
		return "none"
	case s != nil && s.Running:
		return "running"
	case s == nil || s.LastRunAt == 0:
		return "never"
	case !s.OK:
		return "failed"
	case s.LastOkAt == 0 || now-s.LastOkAt > int64(2*b.Refresh.EveryMinutes)*60000:
		return "stale"
	}
	return "ok"
}

// Rule 10: MergeRefresh applies a refresh script's output to the rows. Hand, paste and share rows are never touched.
type OutputRow struct {
	Key   string         `json:"key"`
	Cells map[string]any `json:"cells"`
}

type Output struct {
	Complete bool        `json:"complete"`
	Rows     []OutputRow `json:"rows"`
}

type MergeResult struct {
	Rows                    []Row
	Added, Updated, Removed int
}

func MergeRefresh(rows []Row, out Output, cols []Column) (MergeResult, error) {
	seen := map[string]bool{}
	for _, o := range out.Rows {
		if seen[o.Key] {
			return MergeResult{}, errors.New("duplicate key")
		}
		seen[o.Key] = true
	}
	cellsOf := func(named map[string]any) map[string]any {
		res := map[string]any{}
		for n, raw := range named {
			c := columnNamed(cols, n)
			if c == nil {
				continue
			}
			if v, err := ParseCell(c.Type, raw, *c); err == nil {
				res[c.ID] = v
			}
		}
		return res
	}
	var res MergeResult
	var kept []Row
	for _, r := range rows {
		if r.Source != "refresh" {
			kept = append(kept, r)
			continue
		}
		o := outputRow(out.Rows, r.Key)
		if o == nil {
			if out.Complete {
				res.Removed++
			} else {
				kept = append(kept, r)
			}
			continue
		}
		merged := make(map[string]any, len(r.Cells))
		for k, v := range r.Cells {
			merged[k] = v
		}
		for k, v := range cellsOf(o.Cells) {
			merged[k] = v
		}
		r.Cells = merged
		kept = append(kept, r)
		res.Updated++
	}
	order := 0.0
	for _, r := range rows {
		order = math.Max(order, r.Order)
	}
	for _, o := range out.Rows {
		if refreshRowHasKey(rows, o.Key) {
			continue
		}
		order++
		key := o.Key
		kept = append(kept, Row{Key: &key, Order: order, Source: "refresh", Untrusted: true, Cells: cellsOf(o.Cells)})
		res.Added++
	}
	res.Rows = kept
	return res, nil
}

// Rule 11: RefreshItem is the Now card for a failed run; nil for a good run.
type Card struct {
	ID   string `json:"id"`
	Lane string `json:"lane"`
	Text string `json:"text"`
}

func RefreshItem(b Board, ok bool) *Card {
	if ok {
		return nil
	}
	return &Card{ID: "board-refresh:" + b.ID, Lane: "now", Text: b.Name + ": refresh failed"}
}

// --- helpers ---

func contains(list []string, s string) bool { return indexOf(list, s) >= 0 }

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

func indexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

func columnNamed(cols []Column, name string) *Column {
	for i := range cols {
		if strings.EqualFold(cols[i].Name, name) {
			return &cols[i]
		}
	}
	return nil
}

func outputRow(rows []OutputRow, key *string) *OutputRow {
	if key == nil {
		return nil
	}
	for i := range rows {
		if rows[i].Key == *key {
			return &rows[i]
		}
	}
	return nil
}

func refreshRowHasKey(rows []Row, key string) bool {
	for _, r := range rows {
		if r.Source == "refresh" && r.Key != nil && *r.Key == key {
			return true
		}
	}
	return false
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func boolNum(v any) float64 {
	if b, _ := v.(bool); b {
		return 1
	}
	return 0
}

// rawString is String(raw) in the README's rules: numbers without trailing zeros, booleans as true/false.
func rawString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
