package live

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
)

func read[T any](t *testing.T, group string) []T {
	t.Helper()
	b, err := os.ReadFile("../../contract/live/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]json.RawMessage
	var out []T
	if err := json.Unmarshal(b, &all); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(all[group], &out); err != nil || len(out) == 0 {
		t.Fatalf("%s: %d cases, %v", group, len(out), err)
	}
	return out
}

func TestReadOnlyHears(t *testing.T) {
	want := read[string](t, "readOnly")
	for _, w := range want {
		if !readOnly[w] {
			t.Errorf("%s is missing", w)
		}
	}
	if len(want) != len(readOnly) {
		t.Errorf("%v, the cases say %v", readOnly, want)
	}
}

func TestTellsCases(t *testing.T) {
	for _, c := range read[struct {
		Name   string
		Viewer struct {
			Key, Person, Device string
			People              int
		}
		Changed []map[string]any
		Expect  []string
	}](t, "tells") {
		v := viewer{Owner: c.Viewer.Key == "owner", ReadOnly: c.Viewer.Key == "readOnly", Person: c.Viewer.Person, People: c.Viewer.People, Device: c.Viewer.Device}
		cs := []change{}
		for _, m := range c.Changed {
			x := change{}
			x.What, _ = m["what"].(string)
			x.Device, _ = m["device"].(string)
			x.Owner, x.Row = m["owner"].(string)
			x.Shared, _ = m["shared"].(bool)
			cs = append(cs, x)
		}
		if got := tells(v, cs); !reflect.DeepEqual(got, c.Expect) {
			t.Errorf("%s: %v, want %v", c.Name, got, c.Expect)
		}
	}
}

func TestNudgesCases(t *testing.T) {
	for _, c := range read[struct {
		Name   string
		Since  int
		Expect []int
	}](t, "nudges") {
		got := []int{}
		for s := 0; s <= min(c.Since, 20000); s++ { // the seconds at which one more is due
			if nudges(time.Duration(s)*time.Second) > len(got) {
				got = append(got, s)
			}
		}
		if !reflect.DeepEqual(got, c.Expect) {
			t.Errorf("%s: %v, want %v", c.Name, got, c.Expect)
		}
	}
}

func TestServiceCases(t *testing.T) {
	for _, c := range read[struct {
		Name, Service string
		Expect        bool
	}](t, "service") {
		if services.MatchString(c.Service) != c.Expect {
			t.Errorf("%s: %q", c.Name, c.Service)
		}
	}
}

func TestRingsCases(t *testing.T) {
	for _, c := range read[struct {
		Name     string
		Card     cards.Card
		Lane     string
		Standing int64
		Told     []string
		Expect   *string
	}](t, "rings") {
		d := newDesk()
		d.Standing[c.Card.ID] = c.Standing
		for _, id := range c.Told {
			d.Rung[id] = rung{At: time.Now().UnixMilli()}
		}
		d.look(time.Now(), false, []shown{{c.Card, c.Lane}}, nil, "")
		got := []string{}
		for id := range d.waits {
			got = append(got, id)
		}
		want := []string{}
		if c.Expect != nil {
			want = append(want, *c.Expect)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", c.Name, got, want)
		}
	}
}

// at is a case's clock: seconds.
func at(s float64) time.Time {
	return time.Unix(1_800_000_000, 0).Add(time.Duration(s * float64(time.Second)))
}

type caseDevice struct {
	ID, As, Person string
	Line, Push     bool
	Used           float64
}

func seated(ds []caseDevice) []seat {
	out := []seat{}
	for _, d := range ds {
		out = append(out, seat{holder{d.ID, d.As, d.Person, d.Line, at(d.Used)}, d.Push})
	}
	return out
}

func TestOwnersCases(t *testing.T) {
	type owns struct {
		Device string   `json:"device"`
		On     []string `json:"on"`
	}
	for _, c := range read[struct {
		Name  string
		Alert struct {
			Person, Device string
			Alert          []string
		}
		Now     float64
		Devices []caseDevice
		Expect  []owns
	}](t, "owners") {
		hs := []holder{}
		for _, s := range seated(c.Devices) {
			hs = append(hs, s.holder)
		}
		if c.Alert.Device != "" {
			hs, c.Alert.Person = only(c.Alert.Device, hs)
		}
		got := []owns{}
		for _, slot := range slots(cards.Card{Alert: c.Alert.Alert}) {
			if o := own(c.Alert.Alert, slot, c.Alert.Person, hs, nil, at(c.Now)); o != nil {
				got = append(got, owns{o.Device, o.On})
			}
		}
		if !reflect.DeepEqual(got, c.Expect) {
			t.Errorf("%s: %v, want %v", c.Name, got, c.Expect)
		}
	}
}

func TestStories(t *testing.T) {
	for _, c := range read[struct {
		Name  string
		Alert struct {
			Person string
			Alert  []string
		}
		Devices []caseDevice
		Steps   []struct {
			At     float64
			Told   *[][2]string
			Take   string
			Expect int
			Device string
			Set    json.RawMessage
		}
	}](t, "stories") {
		d := newDesk()
		card := cards.Card{ID: "c", Lane: cards.LaneNow, Alert: c.Alert.Alert, Ring: "r"}
		for _, s := range c.Steps {
			for i := range c.Devices {
				if c.Devices[i].ID == s.Device {
					if err := json.Unmarshal(s.Set, &c.Devices[i]); err != nil {
						t.Fatal(err)
					}
				}
			}
			tell, _, _ := d.look(at(s.At), false, []shown{{card, card.Lane}}, seated(c.Devices), c.Alert.Person)
			got := [][2]string{}
			for _, x := range tell {
				got = append(got, [2]string{x.Device, x.How})
			}
			if s.Told != nil && !reflect.DeepEqual(got, *s.Told) {
				t.Errorf("%s, at %v: told %v, want %v", c.Name, s.At, got, *s.Told)
			}
			if s.Take != "" {
				if ok, _ := d.take("c#r", s.Take, at(s.At)); ok != (s.Expect == 200) {
					t.Errorf("%s, at %v: %s takes: %v, want %d", c.Name, s.At, s.Take, ok, s.Expect)
				}
			}
		}
	}
}

// What the stories leave out.
func TestDesk(t *testing.T) {
	phone := caseDevice{ID: "s25", As: "phone", Person: "t", Push: true}
	wall := caseDevice{ID: "wall", As: "tablet", Line: true}
	look := func(d *desk, s float64, first bool, ds []caseDevice, cs ...cards.Card) string {
		all := []shown{}
		for _, c := range cs {
			all = append(all, shown{c, c.Lane})
		}
		tell, _, _ := d.look(at(s), first, all, seated(ds), "t")
		return fmt.Sprint(tell)
	}
	a := cards.Card{ID: "a", Lane: cards.LaneNow, UpdatedAt: 1}
	b := cards.Card{ID: "b", Lane: cards.LaneNow, UpdatedAt: 2}

	d := newDesk()
	if got := look(d, 0, true, []caseDevice{phone}, a); got != "[]" {
		t.Errorf("what stood before the hub first looked is old news: %s", got)
	}
	if got := look(d, 1, false, []caseDevice{phone}, a, b); got != "[{s25 nudge}]" {
		t.Errorf("a new card: %s", got)
	}
	d.answered("s25")
	if got := look(d, 40, false, []caseDevice{phone}, a, b); got != "[]" {
		t.Errorf("a phone that answered is left alone: %s", got)
	}
	if got := look(d, 41, false, []caseDevice{phone}, a); got != "[]" || len(d.mine("s25")) != 0 {
		t.Errorf("dealt with elsewhere, it waits no more: %s %v", got, d.mine("s25"))
	}

	// The wall and the phone are two places of one alert; a wall that stays silent gives nothing to a phone that rings anyway.
	both := cards.Card{ID: "r", Lane: cards.LaneNow, Alert: []string{"phone", "tablet"}, Ring: "1"}
	d = newDesk()
	if got := look(d, 0, false, []caseDevice{phone, wall}, both); got != "[{s25 nudge} {wall line}]" {
		t.Errorf("both: %s", got)
	}
	if ok, _ := d.take("r#1", "s25", at(1)); !ok {
		t.Error("the phone takes its place")
	}
	if ok, _ := d.take("r#1", "wall", at(2)); !ok {
		t.Error("the wall takes its own")
	}
	if look(d, 3, false, []caseDevice{phone, wall}, both); len(d.waits) != 0 {
		t.Error("both rang")
	}
	// The wall alone, asleep: ten seconds later the phone has it.
	only := cards.Card{ID: "w", Lane: cards.LaneNow, Alert: []string{"tablet"}, Ring: "1"}
	d = newDesk()
	look(d, 0, false, []caseDevice{phone, wall}, only)
	if got := look(d, 10, false, []caseDevice{phone, wall}, only); got != "[{s25 nudge}]" {
		t.Errorf("a wall that does not take it: %s", got)
	}
	if ok, _ := d.take("w#1", "wall", at(11)); ok {
		t.Error("too late")
	}

	// Sent to the wall: the phone in the hand hears nothing, and gets nothing when the wall sleeps (VG1).
	sent := only
	sent.ID, sent.For = "sent:1", "wall"
	d = newDesk()
	if got := look(d, 0, false, []caseDevice{phone, wall}, sent); got != "[{wall line}]" {
		t.Errorf("sent to the wall: %s", got)
	}
	if got := look(d, 10, false, []caseDevice{phone, wall}, sent); got != "[]" {
		t.Errorf("the phone rang for what went to the wall: %s", got)
	}

	// A phone whose line died without a word is nudged after ten seconds.
	open := phone
	open.Line, open.Used = true, 0
	d = newDesk()
	if got := look(d, 0, false, []caseDevice{open}, b); got != "[{s25 line}]" {
		t.Errorf("an open phone hears it by its line: %s", got)
	}
	if got := look(d, 10, false, []caseDevice{open}, b); got != "[{s25 nudge}]" {
		t.Errorf("no answer: %s", got)
	}

	// A card in the Log is not written down, and rings when it comes to Now.
	old := cards.Card{ID: "l", Lane: cards.LaneLog, UpdatedAt: 5}
	d = newDesk()
	if look(d, 0, false, []caseDevice{phone}, old); len(d.Standing) != 0 {
		t.Error("the Log is not counted")
	}
	old.Lane, old.UpdatedAt = cards.LaneNow, 9
	if got := look(d, 1, false, []caseDevice{phone}, old); got != "[{s25 nudge}]" {
		t.Errorf("out of the Log: %s", got)
	}
}
