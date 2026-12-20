package boards

import (
	"path/filepath"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
)

// A board with no rows is found by its name (bc-08).
func TestEmptyBoardHasSearchDoc(t *testing.T) {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Add([]store.Change{{Table: "boards", ID: "b1", UpdatedAt: 5, DeviceID: "hub",
		Data: []byte(`{"id":"b1","name":"Gifts","owner":"tudy"}`)}}); err != nil {
		t.Fatal(err)
	}
	docs, err := loadSearch(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].Title != "Gifts" || docs[0].Group != "boards" || docs[0].Open != "/boards/b1" {
		t.Fatalf("docs = %+v", docs)
	}
}
