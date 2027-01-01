package things

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"
)

// group is the cases of one rule; each rule's test reads the fields it needs.
type group []struct {
	Name     string
	Caller   Caller
	Text     string
	Lines    bool
	Call     string
	Body     map[string]any
	File     Sent
	PlaceID  *string
	Places   []Place
	Room     string
	Things   []json.RawMessage
	Warranty *string
	Today    string
	Job      Job
	On       string
	Seen     json.RawMessage
	Set      map[string]any
	Now      json.RawMessage
	Sent     int64
	Answered int64
	Expect   any
}

func readCases(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("../../contract/things/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	return all
}

// full is a thing of a case, which names only the fields it is about.
func full(t *testing.T, raw json.RawMessage) Thing {
	t.Helper()
	var x Thing
	if err := json.Unmarshal(raw, &x); err != nil {
		t.Fatal(err)
	}
	if x.Name == "" {
		x.Name = x.ID
	}
	return x
}

func ids(ts []Thing) []string {
	out := []string{}
	for _, x := range ts {
		out = append(out, x.ID)
	}
	return out
}

// Every case of the contract but the reminders (rules 14 and 15, which come with remind.go). The stories are in module_test.go.
func TestContractCases(t *testing.T) {
	all := readCases(t)
	var shared []Place
	if err := json.Unmarshal(all["places"], &shared); err != nil {
		t.Fatal(err)
	}
	elsewhere := []string{"version", "places", "callers", "stories", "reminders", "nineAt"}
	for name, raw := range all {
		if slices.Contains(elsewhere, name) {
			continue
		}
		var cases group
		if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
			t.Fatalf("%s: %d cases, %v", name, len(cases), err)
		}
		for _, c := range cases {
			var ts []Thing
			for _, x := range c.Things {
				ts = append(ts, full(t, x))
			}
			var got any
			switch name {
			case "mayOpen":
				got = MayOpen(c.Caller)
			case "clean":
				got = Clean(c.Text, c.Lines)
			case "valid":
				got = Valid(c.Call, c.Body)
			case "takes":
				got = Takes(c.File)
			case "placeWords":
				got = PlaceWords(c.PlaceID, shared)
			case "placeOrder":
				got = PlaceOrder(c.Places)
			case "roomPage":
				got = RoomPage(c.Room, ts, shared)
			case "byName":
				got = ids(ByName(ts))
			case "tags":
				got = Tags(ts)
			case "daysLeft":
				got = DaysLeft(c.Warranty, c.Today)
			case "needs":
				got = Needs(ts, c.Today)
			case "dates":
				got = Dates(ts, c.Today)
			case "nextDate":
				got = NextDate(c.Job, c.On)
			case "clash":
				got = Clash(full(t, c.Seen), c.Set, full(t, c.Now))
			case "nextV":
				got = NextV(c.Sent, c.Answered)
			default:
				t.Fatalf("cases.json has %q, which no rule here answers", name)
			}
			if !reflect.DeepEqual(as[any](got), c.Expect) {
				t.Errorf("%s, %s: got %v, want %v", name, c.Name, as[any](got), c.Expect)
			}
		}
	}
}

// What a wrong sender could do that the cases don't name.
func TestRulesEnd(t *testing.T) {
	next := "9999-12-01"
	got := make(chan *string, 1)
	go func() { got <- NextDate(Job{Next: &next, Every: 1, Day: 1}, "9999-12-31") }()
	select {
	case d := <-got:
		if d != nil {
			t.Errorf("after the last year: %s, want none", *d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("NextDate never ends at the last year")
	}
	pdf := Thing{Files: []File{{SHA256: "A", Kind: "receipt", Mime: "application/pdf"}}}
	if _, ok := Apply(pdf, map[string]any{"files": []any{map[string]any{"sha256": "A", "kind": "photo"}}}, 1); ok {
		t.Error("a PDF became a photo")
	}
	if n := fileName(`C:\bills\`+"  a\tb.pdf", "receipt"); n != "a b.pdf" {
		t.Errorf("file name %q", n)
	}
	if n := fileName("", "receipt"); n != "Receipt" {
		t.Errorf("no file name: %q", n)
	}
}
