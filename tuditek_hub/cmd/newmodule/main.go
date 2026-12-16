// Command newmodule writes an empty module: modules/<name>/ with module.go, cards.go, actions.go and module_test.go,
// the shape docs/ADD-A-MODULE.md describes. It refuses a name that is not a Go package name and a folder that
// already exists. Wiring the module into cmd/hub/main.go is a separate edit (HB18 adds a check for it).
package main

import (
	"bytes"
	"fmt"
	"go/format"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
)

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

type data struct {
	Name  string // the package name and change table, for example "chores"
	Title string // the name as a card title, for example "Chores"
}

// The templates are Go source. A ~ stands for a backtick, which a Go raw string cannot hold (struct tags need them).
var files = []struct{ name, src string }{
	{"module.go", `// Package [[.Name]] holds the [[.Name]] module: its data and rules. Only this module writes its table.
package [[.Name]]

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/tudy/tuditek-hub/core/store"
)

// table is this module's change table.
const table = "[[.Name]]"

// Item is one entry the module keeps. ID is the change id; At is when it was added (epoch milliseconds).
type Item struct {
	ID   string
	Text string
	At   int64
}

type data struct {
	Text string ~json:"text"~
}

// Items returns the live entries in the store's order. Deleted entries are left out.
func Items(s *store.Store) ([]Item, error) {
	rows, err := s.Latest(table)
	if err != nil {
		return nil, err
	}
	out := []Item{}
	for _, r := range rows {
		if r.Deleted {
			continue
		}
		var d data
		if err := json.Unmarshal(r.Data, &d); err != nil {
			return nil, fmt.Errorf("[[.Name]] %s: %w", r.ID, err)
		}
		out = append(out, Item{ID: r.ID, Text: d.Text, At: r.UpdatedAt})
	}
	return out, nil
}

// Add stores a new entry at now (epoch milliseconds). Empty text is refused.
// shortcut: the id is the time in milliseconds, so two adds on one device in one millisecond collide; upgrade to random ids when that happens.
func Add(s *store.Store, text string, now int64, device string) error {
	if text == "" {
		return errors.New("[[.Name]]: text is empty")
	}
	b, err := json.Marshal(data{Text: text})
	if err != nil {
		return err
	}
	_, err = s.Add([]store.Change{{Table: table, ID: fmt.Sprint(now), UpdatedAt: now, DeviceID: device, Data: b}})
	return err
}

// Remove deletes the entry with id, at now (epoch milliseconds).
func Remove(s *store.Store, id string, now int64, device string) error {
	_, err := s.Add([]store.Change{{Table: table, ID: id, UpdatedAt: now, DeviceID: device, Deleted: true}})
	return err
}
`},
	{"cards.go", `package [[.Name]]

import (
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/store"
)

// Source is the cards source of the [[.Name]] module: one list card in the Today lane.
// A read error leaves the card out rather than blanking the screens.
func Source(s *store.Store) cards.Source {
	return func(now time.Time) []cards.Card {
		items, err := Items(s)
		if err != nil {
			return nil
		}
		return []cards.Card{cardAt(items, now)}
	}
}

func cardAt(items []Item, now time.Time) cards.Card {
	c := cards.Card{ID: table, Kind: cards.KindList, Lane: cards.LaneToday, Title: "[[.Title]]", UpdatedAt: now.UnixMilli()}
	for _, it := range items {
		c.Items = append(c.Items, cards.Item{Label: it.Text})
	}
	if len(items) == 0 {
		c.Body = "Nothing yet"
	}
	return c
}
`},
	{"actions.go", `package [[.Name]]

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/store"
)

// Register adds the module's actions to the door:
//   [[.Name]].add     safe: a phone, tablet or the web view may add an entry
//   [[.Name]].remove  desk only: removing stays at the desk, the door refuses it from a phone
func Register(reg *actions.Registry, s *store.Store) {
	reg.Register("[[.Name]].add", "hub", true, func(args json.RawMessage) error {
		var a struct {
			Text string ~json:"text"~
		}
		if err := json.Unmarshal(args, &a); err != nil || a.Text == "" {
			return errors.New("[[.Name]].add needs text")
		}
		return Add(s, a.Text, time.Now().UnixMilli(), "hub")
	})
	reg.Register("[[.Name]].remove", "hub", false, func(args json.RawMessage) error {
		var a struct {
			ID string ~json:"id"~
		}
		if err := json.Unmarshal(args, &a); err != nil || a.ID == "" {
			return errors.New("[[.Name]].remove needs id")
		}
		return Remove(s, a.ID, time.Now().UnixMilli(), "hub")
	})
}
`},
	{"module_test.go", `package [[.Name]]

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/store"
)

func open(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestAddListRemove(t *testing.T) {
	s := open(t)
	if err := Add(s, "first", 1000, "hub"); err != nil {
		t.Fatal(err)
	}
	items, err := Items(s)
	if err != nil || len(items) != 1 || items[0].Text != "first" {
		t.Fatalf("items: %+v %v", items, err)
	}
	if err := Remove(s, items[0].ID, 2000, "hub"); err != nil {
		t.Fatal(err)
	}
	if items, _ := Items(s); len(items) != 0 {
		t.Fatalf("removed entry still listed: %+v", items)
	}
}

func TestEmptyTextIsRefused(t *testing.T) {
	if err := Add(open(t), "", 1000, "hub"); err == nil {
		t.Fatal("empty text was accepted")
	}
}

func TestCardShowsEntriesAndEmptyState(t *testing.T) {
	s := open(t)
	now := time.UnixMilli(5000)
	if c := Source(s)(now); len(c) != 1 || c[0].Body != "Nothing yet" {
		t.Fatalf("empty card: %+v", c)
	}
	if err := Add(s, "milk", 1000, "hub"); err != nil {
		t.Fatal(err)
	}
	c := Source(s)(now)
	if len(c) != 1 || len(c[0].Items) != 1 || c[0].Items[0].Label != "milk" {
		t.Fatalf("card: %+v", c)
	}
	if c[0].Kind != cards.KindList || c[0].Lane != cards.LaneToday {
		t.Fatalf("kind and lane: %s %s", c[0].Kind, c[0].Lane)
	}
}

func TestDoorAddsFromAPhoneAndRefusesRemove(t *testing.T) {
	s := open(t)
	reg := actions.NewRegistry()
	Register(reg, s)
	door := actions.Routes(http.NewServeMux(), s, reg)
	now := time.Now().UnixMilli()

	add, _ := json.Marshal(map[string]string{"text": "milk"})
	if status, err := door.Submit("add-1", "[[.Name]].add", add, now, "phone"); err != nil || status != "done" {
		t.Fatalf("add from phone: %q %v", status, err)
	}
	rm, _ := json.Marshal(map[string]string{"id": "1"})
	if status, _ := door.Submit("rm-1", "[[.Name]].remove", rm, now, "phone"); status != "refused" {
		t.Fatalf("remove from phone: want refused, got %q", status)
	}
}
`},
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/newmodule <name>, for example: go run ./cmd/newmodule chores")
		os.Exit(2)
	}
	if err := generate(".", os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "newmodule:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote modules/%s/ (4 files). Next: wire it into cmd/hub/main.go, see docs/ADD-A-MODULE.md\n", os.Args[1])
}

// generate writes modules/<name>/ under root. Every file is gofmt'd, so a template that is not Go fails here.
func generate(root, name string) error {
	if !nameRE.MatchString(name) || token.IsKeyword(name) {
		return fmt.Errorf("module name %q: use lowercase letters and digits, starting with a letter, not a Go keyword (for example \"chores\")", name)
	}
	dir := filepath.Join(root, "modules", name)
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("%s already exists: pick another name, or move that folder away first", dir)
	}
	d := data{Name: name, Title: strings.ToUpper(name[:1]) + name[1:]}
	out := make([][]byte, len(files))
	for i, f := range files {
		src, err := render(f.src, d)
		if err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
		out[i] = src
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for i, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f.name), out[i], 0o644); err != nil {
			return err
		}
	}
	return nil
}

func render(src string, d data) ([]byte, error) {
	t, err := template.New("f").Delims("[[", "]]").Parse(strings.ReplaceAll(src, "~", "`"))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, d); err != nil {
		return nil, err
	}
	return format.Source(buf.Bytes())
}
