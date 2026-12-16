package cards

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCheckRefusesBadCards(t *testing.T) {
	cases := map[string]Card{
		"no id":    {Kind: KindList, Lane: LaneNow},
		"bad kind": {ID: "a", Kind: "table", Lane: LaneNow},
		"bad lane": {ID: "a", Kind: KindList, Lane: "later"},
	}
	for name, c := range cases {
		if err := c.Check(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestCardJSONHasArraysNotNull(t *testing.T) {
	c := Card{ID: "a", Kind: KindMessage, Lane: LaneToday, Title: "Hi", UpdatedAt: 5}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(c)
	s := string(b)
	for _, want := range []string{`"items":[]`, `"actions":[]`, `"updatedAt":5`, `"lane":"today"`} {
		if !strings.Contains(s, want) {
			t.Errorf("json %s misses %s", s, want)
		}
	}
}

func TestRegistryDropsBadCards(t *testing.T) {
	r := NewRegistry()
	r.Register(func(now time.Time) []Card {
		return []Card{{ID: "ok", Kind: KindChart, Lane: LaneLog}, {ID: "bad", Kind: "nope", Lane: LaneLog}}
	})
	got := r.All(time.Now())
	if len(got) != 1 || got[0].ID != "ok" {
		t.Fatalf("want only the valid card, got %+v", got)
	}
}
