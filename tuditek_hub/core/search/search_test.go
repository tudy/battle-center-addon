package search

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

type caseFile struct {
	Normalize []struct {
		Name, Text, Expect string
	}
	Tokens []struct {
		Name, Query string
		Expect      []string
	}
	Items  []Doc
	Search []struct {
		Name, Q string
		Viewer  Viewer
		Expect  []struct {
			Group string
			Total int
			IDs   []string `json:"ids"`
		}
	}
}

func same(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestContractCases runs every case of contract/search/cases.json against the rules.
func TestContractCases(t *testing.T) {
	raw, err := os.ReadFile("../../contract/search/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c caseFile
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	for _, n := range c.Normalize {
		if got := normalize(n.Text); got != n.Expect {
			t.Errorf("%s: normalize(%q) = %q, want %q", n.Name, n.Text, got, n.Expect)
		}
	}
	for _, n := range c.Tokens {
		if got := tokens(n.Query); !same(got, n.Expect) {
			t.Errorf("%s: tokens(%q) = %v, want %v", n.Name, n.Query, got, n.Expect)
		}
	}
	for _, n := range c.Search {
		groups := Rank(c.Items, n.Q, n.Viewer)
		if len(groups) != len(n.Expect) {
			t.Errorf("%s: got %d groups, want %d", n.Name, len(groups), len(n.Expect))
			continue
		}
		for i, g := range groups {
			ids := []string{}
			for _, h := range g.Hits {
				ids = append(ids, h.Doc.ID)
			}
			want := n.Expect[i]
			if g.Group != want.Group || g.Total != want.Total || !same(ids, want.IDs) {
				t.Errorf("%s: group %d = %s %d %v, want %s %d %v", n.Name, i, g.Group, g.Total, ids, want.Group, want.Total, want.IDs)
			}
		}
	}
}

// TestTenThousandItemsUnder200ms measures one query over 10 000 indexed items.
func TestTenThousandItemsUnder200ms(t *testing.T) {
	items := make([]Doc, 10000)
	for i := range items {
		items[i] = Doc{ID: fmt.Sprint("t", i), Group: "tasks", Title: fmt.Sprintf("Task %d pay the rent %d", i, i%97), Owner: "tudy", UpdatedAt: int64(i)}
	}
	es := prepareAll(items)
	start := time.Now()
	groups := rank(es, "rent 9", Viewer{Viewer: "tudy"})
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Fatalf("query took %v, want under 200ms", d)
	}
	if len(groups) == 0 {
		t.Fatal("no answer for a query that matches")
	}
}
