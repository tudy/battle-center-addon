package search

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
)

// TestNotesSource: a note's text is searched and its subtitle is the first line of the text.
func TestNotesSource(t *testing.T) {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	data := json.RawMessage(`{"title":"Shopping","text":"Milk\nEggs and bread","link":null,"owner":"tudy","shared":true}`)
	if _, err := s.Add([]store.Change{{Table: "notes", ID: "n1", UpdatedAt: 5, DeviceID: "hub", Data: data}}); err != nil {
		t.Fatal(err)
	}
	ix := New(s, nil, CoreSources()...)
	groups, err := ix.Query("eggs", Viewer{Viewer: "tudy"})
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Group != "notes" || groups[0].Total != 1 {
		t.Fatalf("want one notes match, got %+v", groups)
	}
	if h := groups[0].Hits[0]; h.Doc.ID != "n1" || h.Doc.Subtitle != "Milk" || h.Doc.Open != "/notes/n1" {
		t.Fatalf("want n1 with subtitle Milk and open /notes/n1, got %+v", h.Doc)
	}
}
