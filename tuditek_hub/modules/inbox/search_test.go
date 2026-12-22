package inbox

import (
	"testing"

	"github.com/tudy/tuditek-hub/core/crypt"
	"github.com/tudy/tuditek-hub/core/search"
	"github.com/tudy/tuditek-hub/core/store"
)

// found is how many messages q finds for tudy, who has opened the inbox.
func found(t *testing.T, ix *search.Index, q string) int {
	t.Helper()
	gs, err := ix.Query(q, search.Viewer{Viewer: "tudy", Include: []string{"inbox"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(gs) == 0 {
		return 0
	}
	return gs[0].Total
}

// A message leaves the search as soon as it is removed or has expired.
func TestRemovedAndExpiredLeaveSearch(t *testing.T) {
	r := newRig(t)
	r.post("the violet umbrella", t0-60000)
	r.post("the copper kettle", t0-120000)
	ix := search.New(r.s, nil, SearchSource(r.key))
	if found(t, ix, "umbrella") != 1 || found(t, ix, "kettle") != 1 || found(t, ix, "mum") != 2 {
		t.Fatal("both messages must be found first, by text and by chat name")
	}
	id := MessageID("whatsapp", "c7f3", t0-60000)
	if _, err := r.s.Add([]store.Change{{Table: tblMessages, ID: id, UpdatedAt: t0 + 1, DeviceID: hubDevice, Deleted: true}}); err != nil {
		t.Fatal(err)
	}
	if found(t, ix, "umbrella") != 0 || found(t, ix, "kettle") != 1 {
		t.Fatal("a removed message must leave the search, and only that one")
	}
	if n, err := Sweep(r.s, t0+2*dayMs, 1); err != nil || n != 1 {
		t.Fatalf("sweep: %d %v", n, err)
	}
	if found(t, ix, "kettle") != 0 {
		t.Fatal("an expired message must leave the search")
	}
}

// A message sealed with another key is left out; the rest is still found.
func TestUnopenableMessageDoesNotStopSearch(t *testing.T) {
	r := newRig(t)
	r.post("the violet umbrella", t0-60000)
	k2, err := crypt.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	other := &api{s: r.s, key: k2}
	if err := other.writeMessage("whatsapp:x:1", t0, "phone-1", Message{App: "whatsapp", ConversationID: "x", ConversationName: "Zed", Text: "umbrella", Owner: "tudy"}); err != nil {
		t.Fatal(err)
	}
	if n := found(t, search.New(r.s, nil, SearchSource(r.key)), "umbrella"); n != 1 {
		t.Fatalf("want the one message that opens, got %d", n)
	}
}
