package triggers

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

// result is the door's answer for one hub action of a tap.
type result struct {
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// Routes serves POST /v1/triggers/{tagId} and GET /v1/triggers. Register them on the mux that sync.Routes guards,
// so the Bearer token covers them. A run posts one Log card "{name} tapped" through f.
func Routes(mux *http.ServeMux, s *store.Store, door *actions.Door, f *feed.Feed) {
	mux.HandleFunc("POST /v1/triggers/{tagId}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IssuedAt int64  `json:"issuedAt"`
			Device   string `json:"device"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "body needs issuedAt and device", 400)
			return
		}
		if name, ok := callerOf(door, r); ok { // HB21: a tap is recorded as the device its key belongs to
			body.Device = name
		}
		id := r.PathValue("tagId")
		t, err := Find(s, id)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		runs, err := LastRuns(s)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		now := time.Now().UnixMilli()
		tap := Tap{IssuedAt: body.IssuedAt, ReceivedAt: now, Device: body.Device}
		o := Decide(t, tap, runs[id])
		res := []result{}
		if o.Status == "run" {
			if err := MarkRun(s, id, now, body.Device); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			for _, q := range o.Requests {
				status, detail, err := door.Send(q.Key, q.Kind, q.Args, q.IssuedAt, q.Device)
				if err != nil {
					http.Error(w, err.Error(), 500)
					return
				}
				res = append(res, result{q.Kind, status, detail})
			}
			postCard(f, t, tap, res, o.DeviceActions)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"status": o.Status, "results": res, "deviceActions": o.DeviceActions})
	})

	mux.HandleFunc("GET /v1/triggers", func(w http.ResponseWriter, r *http.Request) {
		list, err := List(s)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(list)
	})
}

// Listed is one sticker as GET /v1/triggers shows it.
type Listed struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Actions   []Action `json:"actions"`
	LastRunAt int64    `json:"lastRunAt"` // 0 when never run
}

// List returns the live stickers sorted by name, each with its last run.
func List(s *store.Store) ([]Listed, error) {
	rows, err := s.Latest(table)
	if err != nil {
		return nil, err
	}
	runs, err := LastRuns(s)
	if err != nil {
		return nil, err
	}
	out := []Listed{}
	for _, r := range rows {
		t, err := Find(s, r.ID)
		if err != nil {
			return nil, err
		}
		if t != nil {
			out = append(out, Listed{ID: t.ID, Name: t.Name, Actions: t.Actions, LastRunAt: runs[t.ID]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// postCard writes the Log card for a run: one item per hub action and per phone action. A feed error is logged;
// the tap still answers.
func postCard(f *feed.Feed, t *Trigger, tap Tap, res []result, device []Action) {
	items := []cards.Item{}
	for _, r := range res {
		items = append(items, cards.Item{Label: r.Kind, Value: r.Status})
	}
	for _, a := range device {
		items = append(items, cards.Item{Label: a.Kind, Value: "set on the phone"})
	}
	c := cards.Card{
		ID: fmt.Sprintf("tag:%s:%d", t.ID, tap.IssuedAt), Kind: cards.KindList, Lane: cards.LaneLog,
		Title: t.Name + " tapped", Items: items,
	}
	if err := f.Post(c); err != nil {
		log.Printf("triggers: card for %s: %v", t.ID, err)
	}
}

// callerOf is the device a request's key belongs to; no door or no key check (tests) means none.
func callerOf(door *actions.Door, r *http.Request) (string, bool) {
	if door == nil || door.Caller == nil {
		return "", false
	}
	return door.Caller(r)
}
