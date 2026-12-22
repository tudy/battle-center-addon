package sync

import (
	"encoding/json"
	"strings"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
)

// householdOwner owns rows that have no person: rows sent with the shared token or a Home Assistant sign-in,
// and rows from before people existed (their owner is not a person id, so only the household sees them unless shared).
const householdOwner = "household"

// Viewer is who asks. The household owner (shared token or Home Assistant sign-in) sees everything.
// Anyone else is a person, seen through people.Visible.
type Viewer struct {
	Household bool   // the household owner: every item
	Person    string // the person whose device key signed the request
	House     bool   // a House screen (tablet, TV)
	Unlocked  bool   // the House PIN has unlocked this screen
	Sole      bool   // Person is the home's only person, so rows with no person are theirs too (people.Unowned)
}

// owner is what a row sent by v gets when it has no owner of its own.
func (v Viewer) owner() string {
	if v.Household || v.Person == "" {
		return householdOwner
	}
	return v.Person
}

// whoDevice is the live device a key belongs to; a nil devices list has none.
func whoDevice(d *auth.Devices, key string) (string, bool) {
	if d == nil {
		return "", false
	}
	return d.Who(key)
}

// itemOf reads the owner and shared flag every item carries in its data.
func itemOf(data json.RawMessage) people.Item {
	var it struct {
		Owner  string `json:"owner"`
		Shared bool   `json:"shared"`
	}
	_ = json.Unmarshal(data, &it) // no readable owner: the item belongs to nobody, so only shared is shown
	return people.Item{Owner: it.Owner, Shared: it.Shared}
}

func (v Viewer) sees(data json.RawMessage) bool {
	it := itemOf(data)
	if v.Sole && people.Unowned(it.Owner) {
		it.Owner = v.Person
	}
	return v.Household || people.Visible(v.Person, v.House, v.Unlocked, it)
}

// VisibleChanges keeps the changes v may see, in their original order.
// shortcut: a deleted row carries no owner once its data is gone, so with two people or more a person sees a shared item's delete only if the row kept its owner, upgrade: keep the owner on tombstones.
func VisibleChanges(v Viewer, cs []store.Change) []store.Change {
	out := []store.Change{}
	for _, c := range cs {
		if v.sees(c.Data) {
			out = append(out, c)
		}
	}
	return out
}

// VisibleTasks keeps the task rows v may see, in their original order.
func VisibleTasks(v Viewer, ts []json.RawMessage) []json.RawMessage {
	out := []json.RawMessage{}
	for _, t := range ts {
		if v.sees(t) {
			out = append(out, t)
		}
	}
	return out
}

// stampOwner gives a row that has no owner the given owner, so every stored row can be shown to someone.
// The hub's own meta rows are left alone.
func stampOwner(c store.Change, owner string) (store.Change, error) {
	if c.Table == "meta" || strings.TrimSpace(itemOf(c.Data).Owner) != "" {
		return c, nil
	}
	var m map[string]any
	if len(c.Data) > 0 && string(c.Data) != "null" {
		if err := json.Unmarshal(c.Data, &m); err != nil {
			return c, err // data that is not an object cannot carry an owner
		}
	}
	if m == nil {
		m = map[string]any{}
	}
	m["owner"] = owner
	b, err := json.Marshal(m)
	c.Data = b
	return c, err
}
