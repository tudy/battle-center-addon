// Package triggers is the tap-sticker module: tapping a cheap NFC sticker runs hub actions or sets a mode.
// The rules are the shared contract in contract/triggers (cases.json is the test suite). The hub runs its own
// kinds through the door; kinds that only the phone can run (timer.start) come back in the answer.
package triggers

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"unicode/utf8"

	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
)

const (
	table      = "triggers"     // one row per tag id: name and actions
	runsTable  = "trigger_runs" // one row per tag id, updated on each run: its last run, for the 3 s duplicate rule
	dupWithin  = 3000           // ms: the same tag twice within this is one tap (phones read a sticker twice)
	staleAfter = 120000         // ms: a tap queued offline longer than this never runs
)

var (
	hubKinds    = map[string]bool{"ha.service": true, "mode.set": true, "notify": true, "task.complete": true}
	deviceKinds = map[string]bool{"timer.start": true}
	idRE        = regexp.MustCompile(`^[a-z2-7]{8}$`)
	tagRE       = regexp.MustCompile(`^tuditek://tag/([a-z2-7]{8})$`)
)

func init() { sync.Shape[data](table) } // what a sticker does must be readable (VF14)

// Action is one step of a sticker, run in order.
type Action struct {
	Kind string          `json:"kind"`
	Args json.RawMessage `json:"args"`
}

// Trigger is a sticker: the tag id and what it does. Name and actions come from outside the hub.
type Trigger struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Actions []Action `json:"actions"`
	Deleted bool     `json:"deleted,omitempty"`
}

// Tap is one read of a sticker: when the phone saw it issued, when the hub received it, and which phone.
type Tap struct {
	IssuedAt   int64  `json:"issuedAt"`
	ReceivedAt int64  `json:"receivedAt"`
	Device     string `json:"device"`
}

// Request is one hub action a tap produces, ready for the door.
type Request struct {
	Key      string          `json:"key"`
	Kind     string          `json:"kind"`
	Args     json.RawMessage `json:"args"`
	IssuedAt int64           `json:"issuedAt"`
	Device   string          `json:"device"`
}

// Outcome is what one tap does: its status, the hub requests and the phone actions.
type Outcome struct {
	Status        string    `json:"status"`
	Requests      []Request `json:"requests"`
	DeviceActions []Action  `json:"deviceActions"`
}

// Parse returns the tag id in a sticker's text, or "" when the text is not one of ours.
func Parse(text string) string {
	if m := tagRE.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// URI is the text the phone writes to a sticker.
func URI(id string) string { return "tuditek://tag/" + id }

// Valid returns nil or the first problem with a sticker, in the contract's order.
func Valid(t Trigger) error {
	switch {
	case !idRE.MatchString(t.ID):
		return errors.New("id must be 8 characters a-z, 2-7")
	case t.Name == "" || utf8.RuneCountInString(t.Name) > 40:
		return errors.New("name must be 1 to 40 characters")
	case len(t.Actions) == 0 || len(t.Actions) > 8:
		return errors.New("a sticker has 1 to 8 actions")
	}
	for _, a := range t.Actions {
		if !hubKinds[a.Kind] && !deviceKinds[a.Kind] {
			return fmt.Errorf("kind %s cannot be on a sticker", a.Kind)
		}
	}
	return nil
}

// Decide is the rule for one tap. lastRunAt is the receivedAt of the tag's last run, 0 when it never ran.
func Decide(t *Trigger, tap Tap, lastRunAt int64) Outcome {
	none := func(status string) Outcome {
		return Outcome{Status: status, Requests: []Request{}, DeviceActions: []Action{}}
	}
	if t == nil || t.Deleted {
		return none("unknown")
	}
	if tap.ReceivedAt-tap.IssuedAt > staleAfter {
		return none("stale")
	}
	if lastRunAt != 0 && tap.ReceivedAt-lastRunAt < dupWithin {
		return none("duplicate")
	}
	o := none("run")
	for i, a := range t.Actions {
		if deviceKinds[a.Kind] {
			o.DeviceActions = append(o.DeviceActions, a)
			continue
		}
		key := fmt.Sprintf("tag:%s:%d:%d", t.ID, tap.IssuedAt, i)
		args := a.Args
		if a.Kind == "task.complete" {
			args = withID(args, key) // the completion id is the key, so the habit ticks once
		}
		o.Requests = append(o.Requests, Request{Key: key, Kind: a.Kind, Args: args, IssuedAt: tap.IssuedAt, Device: tap.Device})
	}
	return o
}

// withID returns args with "id" set to id. Args that are not an object are returned as they are; the door then
// refuses the task.complete, so nothing runs on bad input.
func withID(args json.RawMessage, id string) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return args
	}
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	m["id"], _ = json.Marshal(id)
	out, _ := json.Marshal(m)
	return out
}

type data struct {
	Name    string   `json:"name"`
	Actions []Action `json:"actions"`
}

// Find returns the live, valid sticker for a tag id, or nil when there is none (unknown, deleted or invalid).
func Find(s *store.Store, id string) (*Trigger, error) {
	rows, err := s.Latest(table)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.ID != id || r.Deleted {
			continue
		}
		var d data
		if json.Unmarshal(r.Data, &d) != nil {
			return nil, nil
		}
		t := Trigger{ID: r.ID, Name: d.Name, Actions: d.Actions}
		if Valid(t) != nil {
			return nil, nil
		}
		return &t, nil
	}
	return nil, nil
}

// LastRuns returns the receivedAt of each tag's last run (epoch milliseconds).
func LastRuns(s *store.Store) (map[string]int64, error) {
	rows, err := s.Latest(runsTable)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.ID] = r.UpdatedAt
	}
	return out, nil
}

// MarkRun records that tag ran at now (epoch milliseconds) on device.
func MarkRun(s *store.Store, id string, now int64, device string) error {
	_, err := s.Add([]store.Change{{Table: runsTable, ID: id, UpdatedAt: now, DeviceID: device, Data: json.RawMessage(`{}`)}})
	return err
}
