package sync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/tudy/tuditek-hub/core/store"
)

// together are the tables whose edits are joined field by field (contract/live part 4), each with its fields that only make
// sense as one. Every other table keeps "the later row wins".
var together = map[string][][]string{
	"tasks":          {{"date", "time", "recurrence"}},
	"lists":          {},
	"routines":       {},
	"steps":          {{"seconds", "minSeconds"}, {"kind", "note", "emoji", "items", "breath", "actions", "workout"}},
	"schedules":      {{"time", "days"}},
	"routine_starts": {{"kind", "args"}},
}

// sent is a change as a device posts it. Was holds the fields the person changed, each with the value it had before.
type sent struct {
	store.Change
	Was map[string]json.RawMessage `json:"was"`
}

// clash is a field two devices changed: what stands, and what does not.
type clash struct {
	Table  string                     `json:"table"`
	ID     string                     `json:"id"`
	Fields []string                   `json:"fields"`
	Kept   map[string]json.RawMessage `json:"kept"`
	Lost   map[string]json.RawMessage `json:"lost"`
}

func later(a, b store.Change) bool {
	return a.UpdatedAt > b.UpdatedAt || a.UpdatedAt == b.UpdatedAt && a.DeviceID > b.DeviceID
}

// value is what a field says; a missing one and a null are the same.
func value(raw json.RawMessage) (v any) {
	_ = json.Unmarshal(raw, &v)
	return v
}

func equal(a, b json.RawMessage) bool { return reflect.DeepEqual(value(a), value(b)) }

// stamps are what an app copies from the change into its data.
var stamps = []string{"updatedAt", "deviceId", "deleted"}

// equalRows compares two rows without their stamps.
func equalRows(a, b map[string]json.RawMessage) bool {
	has := func(x, y map[string]json.RawMessage) bool {
		for f := range x {
			if !slices.Contains(stamps, f) && !equal(x[f], y[f]) {
				return false
			}
		}
		return true
	}
	return has(a, b) && has(b, a)
}

// join is rule 17: the row to store (nil: nothing), the row as it then stands, and the clashes. now nil is a new row.
func join(now *store.Change, in sent) (stored *store.Change, row store.Change, clashes []clash) {
	c := in.Change
	if now == nil {
		return &c, c, nil
	}
	wins := later(c, *now)
	whole := func() (*store.Change, store.Change, []clash) {
		if wins {
			return &c, c, clashes
		}
		return nil, *now, clashes
	}
	groups, joins := together[c.Table]
	if !joins || in.Was == nil || c.Deleted || now.Deleted {
		if now.Deleted && !c.Deleted && in.Was != nil && !wins {
			clashes = []clash{{c.Table, c.ID, []string{"deleted"},
				map[string]json.RawMessage{"deleted": json.RawMessage("true")}, map[string]json.RawMessage{"deleted": json.RawMessage("false")}}}
		}
		return whole()
	}
	var cur, mine map[string]json.RawMessage
	if json.Unmarshal(now.Data, &cur) != nil || json.Unmarshal(c.Data, &mine) != nil || cur == nil || mine == nil {
		return whole() // not two rows with fields; the table's own check has its say
	}
	data := maps.Clone(cur)
	done := map[string]bool{"id": true, "owner": true}
	for _, f := range slices.Sorted(maps.Keys(in.Was)) {
		if done[f] || slices.Contains(stamps, f) {
			continue
		}
		fields := []string{f}
		for _, g := range groups {
			if slices.Contains(g, f) {
				fields = g
			}
		}
		differs, clashed := []string{}, false
		for _, x := range fields {
			done[x] = true
			was, named := in.Was[x]
			if !named {
				was = mine[x] // a field of the group that is not named was not changed
			}
			clashed = clashed || !equal(cur[x], was)
			if !equal(cur[x], mine[x]) {
				differs = append(differs, x)
			}
		}
		if len(differs) == 0 {
			continue
		}
		if clashed {
			k := clash{c.Table, c.ID, differs, map[string]json.RawMessage{}, map[string]json.RawMessage{}}
			for _, x := range differs {
				k.Kept[x], k.Lost[x] = cur[x], mine[x]
				if wins {
					k.Kept[x], k.Lost[x] = mine[x], cur[x]
				}
			}
			clashes = append(clashes, k)
		}
		if !clashed || wins {
			for _, x := range fields {
				if v, ok := mine[x]; ok {
					data[x] = v
				} else {
					delete(data, x)
				}
			}
		}
	}
	if wins && equalRows(data, mine) || !wins && equalRows(data, cur) {
		return whole()
	}
	c.UpdatedAt, c.DeviceID = max(now.UpdatedAt, c.UpdatedAt)+1, "hub"
	if _, ok := data["updatedAt"]; ok {
		data["updatedAt"] = json.RawMessage(fmt.Sprint(c.UpdatedAt))
	}
	if _, ok := data["deviceId"]; ok {
		data["deviceId"] = json.RawMessage(`"hub"`)
	}
	b, err := json.Marshal(data)
	if err != nil {
		return whole() // cannot happen: every value came out of JSON
	}
	c.Data = b
	return &c, c, clashes
}

// key names a change for rule 19: the same one sent again has the same key.
func (in sent) key() string {
	b, _ := json.Marshal(in) // a field of it that is not JSON did not come through the decoder
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// settled is what became of a batch: the answer of POST /v1/changes.
type settled struct {
	Seq     int64          `json:"seq"`
	Now     int64          `json:"now"`
	Rows    []store.Change `json:"rows"`
	Clashes []clash        `json:"clashes"`
}

// settle takes a batch that the door let in: clocks, joins, the tables' own rules, then the store. Nothing of a refused batch stays.
func settle(s *store.Store, v Viewer, in []sent) (settled, error) {
	settling.Lock()
	defer settling.Unlock()
	out := settled{Rows: []store.Change{}, Clashes: []clash{}}
	p := newPlacer(s)
	batch, keys := make([]store.Change, 0, len(in)), []string{}
	asked := map[[2]string]store.Change{} // each row as the last change of the batch has it
	came := map[[2]string][]store.Change{}
	for _, c := range in {
		row := [2]string{c.Table, c.ID}
		key := ""
		if _, joins := together[c.Table]; joins && c.Was != nil {
			key = c.key()
		}
		var err error
		if c.Change, err = v.stamp(s, c.Change); err != nil {
			if errors.Is(err, errNotYours) {
				return out, fmt.Errorf("%s %s: %w", c.Table, c.ID, err)
			}
			return out, BadRequest(err)
		}
		asked[row] = c.Change
		if key != "" {
			known, err := s.Joined(key)
			if err != nil {
				return out, err
			}
			if known || slices.Contains(keys, key) {
				continue
			}
			keys = append(keys, key)
			if c.UpdatedAt, err = p.clock(c.Change); err != nil {
				return out, err
			}
			held, ok, err := s.Current(c.Table, c.ID)
			if err != nil {
				return out, err
			}
			for _, b := range came[row] {
				if !ok || later(b, held) {
					held, ok = b, true
				}
			}
			if ok && v.sees(held.Data) { // else the whole row, and nothing about it is answered
				stored, _, clashes := join(&held, c)
				out.Clashes = append(out.Clashes, clashes...)
				if stored == nil {
					continue
				}
				c.Change = *stored
			}
		}
		if c.Change, err = p.place(c.Change); err != nil {
			return out, err
		}
		came[row] = append(came[row], c.Change)
		batch = append(batch, c.Change)
	}
	batch, err := runChecks(s, batch)
	if err != nil {
		return out, refused{err}
	}
	if out.Seq, err = add(s, batch); err != nil {
		return out, err
	}
	out.Now = now().UnixMilli()
	if err := s.Join(keys, out.Now); err != nil {
		return out, err
	}
	for _, c := range in {
		row := [2]string{c.Table, c.ID}
		want, first := asked[row]
		if !first {
			continue
		}
		delete(asked, row)
		held, ok, err := s.Current(c.Table, c.ID)
		if err != nil {
			return out, err
		}
		if ok && v.sees(held.Data) && (held.UpdatedAt != want.UpdatedAt || held.DeviceID != want.DeviceID || !same(held, want)) {
			out.Rows = append(out.Rows, held)
		}
	}
	return out, nil
}
