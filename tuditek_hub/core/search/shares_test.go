package search

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
)

// TestSharesSource puts the contract's share rows in a store and checks the shares source turns them into exactly
// the shares items of cases.json: waiting only, title else file name, always untrusted, opening that share.
func TestSharesSource(t *testing.T) {
	raw, err := os.ReadFile("../../contract/search/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Items     []Doc
		ShareRows []struct {
			ID        string
			UpdatedAt int64
			Row       json.RawMessage
		} `json:"shareRows"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, r := range c.ShareRows {
		if _, err := s.Add([]store.Change{{Table: "shares", ID: r.ID, UpdatedAt: r.UpdatedAt, DeviceID: "hub", Data: r.Row}}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := shares().Load(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	var want []Doc
	for _, d := range c.Items {
		if d.Group == "shares" {
			d.Table = "shares"
			want = append(want, d)
		}
	}
	for i := range got {
		got[i].Subtitle = "" // display only, not in the cases
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("shares source:\n got %+v\nwant %+v", got, want)
	}
}

// TestSharesNoTitleNoFile: a waiting share with neither a title nor a file still shows, as "Shared item".
func TestSharesNoTitleNoFile(t *testing.T) {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	data := json.RawMessage(`{"kind":"text","text":"hello there","status":"waiting","owner":"tudy","untrusted":false}`)
	if _, err := s.Add([]store.Change{{Table: "shares", ID: "x", UpdatedAt: 1, DeviceID: "hub", Data: data}}); err != nil {
		t.Fatal(err)
	}
	ds, err := shares().Load(s, nil)
	if err != nil || len(ds) != 1 || ds[0].Title != "Shared item" || !ds[0].Untrusted {
		t.Fatalf("want one untrusted \"Shared item\", got %+v %v", ds, err)
	}
}
