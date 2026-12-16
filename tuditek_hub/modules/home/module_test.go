package home

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
)

// plain turns any Go value into what JSON reads back as, so it can be compared with a case's expect.
func plain(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func decode[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The shared cases in contract/home/cases.json: every case runs here, from the file itself.
type cases struct {
	Snapshot []struct {
		Name     string          `json:"name"`
		Entities []mirror.Entity `json:"entities"`
		Expect   map[string]any  `json:"expect"`
	} `json:"snapshot"`
	HouseRules []struct {
		Name     string          `json:"name"`
		Entities []mirror.Entity `json:"entities"`
		Local    string          `json:"local"`
		Expect   struct {
			IDs   []string                  `json:"ids"`
			Items map[string]map[string]any `json:"items"`
		} `json:"expect"`
	} `json:"houseRules"`
	ToCard []struct {
		Name   string         `json:"name"`
		Item   Item           `json:"item"`
		Expect map[string]any `json:"expect"`
	} `json:"toCard"`
	Settle []struct {
		Name   string            `json:"name"`
		State  map[string]*int64 `json:"state"`
		IDs    []string          `json:"ids"`
		Now    int64             `json:"now"`
		Expect any               `json:"expect"`
	} `json:"settle"`
	Recorded []struct {
		Name       string         `json:"name"`
		EntityID   string         `json:"entityId"`
		Attributes map[string]any `json:"attributes"`
		Expect     bool           `json:"expect"`
	} `json:"recorded"`
	Replay []struct {
		Name   string `json:"name"`
		Lines  []Rec  `json:"lines"`
		Expect any    `json:"expect"`
	} `json:"replay"`
}

func loadCases(t *testing.T) cases {
	t.Helper()
	raw, err := os.ReadFile("../../contract/home/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c cases
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSnapshotCases(t *testing.T) {
	for _, c := range loadCases(t).Snapshot {
		got := plain(t, TakeSnapshot(c.Entities)).(map[string]any)
		for k, want := range c.Expect {
			if !reflect.DeepEqual(got[k], want) {
				t.Errorf("%s: %s\n got %v\nwant %v", c.Name, k, got[k], want)
			}
		}
	}
}

func TestHouseRulesCases(t *testing.T) {
	for _, c := range loadCases(t).HouseRules {
		items := HouseRules(TakeSnapshot(c.Entities), c.Local)
		if got := plain(t, itemIDs(items)); !reflect.DeepEqual(got, plain(t, c.Expect.IDs)) {
			t.Errorf("%s: ids %v, want %v", c.Name, got, c.Expect.IDs)
		}
		for id, want := range c.Expect.Items {
			var got map[string]any
			for _, it := range items {
				if it.ID == id {
					got = plain(t, it).(map[string]any)
				}
			}
			for k, v := range want {
				if !reflect.DeepEqual(got[k], v) {
					t.Errorf("%s: %s.%s = %v, want %v", c.Name, id, k, got[k], v)
				}
			}
		}
	}
}

func TestToCardCases(t *testing.T) {
	for _, c := range loadCases(t).ToCard {
		got := plain(t, ToCard(c.Item)).(map[string]any)
		delete(got, "updatedAt") // the hub stamps it on post; the contract does not carry it
		if !reflect.DeepEqual(got, c.Expect) {
			t.Errorf("%s:\n got %v\nwant %v", c.Name, got, c.Expect)
		}
	}
}

func TestSettleCases(t *testing.T) {
	for _, c := range loadCases(t).Settle {
		got := plain(t, Settle(c.State, c.IDs, c.Now))
		if !reflect.DeepEqual(got, c.Expect) {
			t.Errorf("%s:\n got %v\nwant %v", c.Name, got, c.Expect)
		}
	}
}

func TestRecordedCases(t *testing.T) {
	for _, c := range loadCases(t).Recorded {
		if got := Recorded(c.EntityID, c.Attributes); got != c.Expect {
			t.Errorf("%s: %v, want %v", c.Name, got, c.Expect)
		}
	}
}

func TestReplayCases(t *testing.T) {
	for _, c := range loadCases(t).Replay {
		if got := plain(t, Replay(c.Lines)); !reflect.DeepEqual(got, c.Expect) {
			t.Errorf("%s:\n got %v\nwant %v", c.Name, got, c.Expect)
		}
	}
}

// fakeSource is a house whose lines the test sends by hand.
type fakeSource struct {
	ents map[string]mirror.Entity
	subs []func(mirror.Line)
}

func (f *fakeSource) Entities() ([]mirror.Entity, bool, int64) {
	out := make([]mirror.Entity, 0, len(f.ents))
	for _, e := range f.ents {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EntityID < out[j].EntityID })
	return out, false, 0
}
func (f *fakeSource) TimeZone() *time.Location       { return time.UTC }
func (f *fakeSource) Subscribe(fn func(mirror.Line)) { f.subs = append(f.subs, fn) }
func (f *fakeSource) send(l mirror.Line) {
	for _, fn := range f.subs {
		fn(l)
	}
}

// recorder counts what the feed would get.
type recorder struct{ posts, clears []string }

func (r *recorder) Post(c cards.Card) error { r.posts = append(r.posts, c.ID); return nil }
func (r *recorder) Clear(id string) error   { r.clears = append(r.clears, id); return nil }

// The test from the plan: PM2.5 goes 80 then 8, home:air posts once and clears 5 minutes after it went.
func TestPM25PostsOnceAndClearsAfterFiveMinutes(t *testing.T) {
	src := &fakeSource{ents: map[string]mirror.Entity{}}
	rec := &recorder{}
	Watch(src, rec)
	pm := func(v string) {
		src.ents[pm25ID] = mirror.Entity{EntityID: pm25ID, State: v, Attributes: map[string]any{}}
	}
	line := func(t int64, local string) mirror.Line { return mirror.Line{Type: "tick", T: t, Local: local} }

	pm("80")
	src.send(line(1_000, "12:00"))
	pm("80")
	src.send(line(2_000, "12:00")) // still bad: not posted again
	pm("8")
	src.send(line(61_000, "12:01"))  // gone: kept
	src.send(line(360_999, "12:06")) // 4:59 after: still kept
	if len(rec.clears) != 0 {
		t.Fatalf("cleared early: %v", rec.clears)
	}
	src.send(line(361_000, "12:06")) // 5 minutes after it went: cleared

	if want := []string{"home:air"}; !reflect.DeepEqual(rec.posts, want) {
		t.Errorf("posts %v, want %v", rec.posts, want)
	}
	if want := []string{"home:air"}; !reflect.DeepEqual(rec.clears, want) {
		t.Errorf("clears %v, want %v", rec.clears, want)
	}
}

func TestOpenIsASafeDeviceAction(t *testing.T) {
	reg := actions.NewRegistry()
	Register(reg)
	for _, k := range reg.Kinds() {
		if k == "open" {
			return
		}
	}
	t.Fatal("open is not registered")
}
