package home

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
)

func TestPresenceCases(t *testing.T) {
	raw, err := os.ReadFile("../../contract/modes/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Presence []struct {
			Name  string
			Lines [][4]any
		}
	}
	if err := json.Unmarshal(raw, &c); err != nil || len(c.Presence) == 0 {
		t.Fatal(err, len(c.Presence))
	}
	for _, x := range c.Presence {
		st := seen{}
		for _, l := range x.Lines {
			var got string
			st, got = next(st, l[1].(string), l[2].(bool), 1+int64(l[0].(float64))*60_000)
			if got != l[3] {
				t.Errorf("%s, minute %v: got %q, want %q", x.Name, l[0], got, l[3])
			}
		}
	}
}

// tvha-004: the rule stood there as if it worked while the phone had sent no place for two weeks.
func TestWhereSaysWhenItCannotKnow(t *testing.T) {
	p := func(states ...string) (out []mirror.Entity) {
		for i, s := range states {
			out = append(out, mirror.Entity{EntityID: "person.p" + string(rune('a'+i)), State: s})
		}
		return out
	}
	for want, ents := range map[string][]mirror.Entity{"": p(), "unknown": p("not_home", "unknown"), "home": p("unknown", "home"), "away": p("not_home", "Work")} {
		if got := where(ents); got != want {
			t.Errorf("%+v: %q, want %q", ents, got, want)
		}
	}
}
