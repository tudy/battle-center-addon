package things

// Rules 14 and 15 of contract/things: the reminders. One morning run over the live store puts its card in the feed of
// both ports. thing_reminders holds what was told ("kind:thing[:job]:date"), the last morning run and the cards posted.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

const (
	tblReminders = "thing_reminders"
	morningRow   = "morning"
	cardRow      = "card:"
)

// Told is what is known of one reminder: the day it was told, and the day it comes back after "In a week".
type Told struct {
	Told  string `json:"told"`
	Again string `json:"again,omitempty"`
	Twice bool   `json:"twice"`
}

func key(e Due) string {
	if e.JobID != "" {
		return e.Kind + ":" + e.ThingID + ":" + e.JobID + ":" + e.Date
	}
	return e.Kind + ":" + e.ThingID + ":" + e.Date
}

// Morning is rule 14's 09:00 run: whether to buzz, and what is told now.
func Morning(things []Thing, state map[string]Told, today string) (bool, map[string]Told) {
	out, buzz := maps.Clone(state), false
	if out == nil {
		out = map[string]Told{}
	}
	for _, e := range Needs(things, today) {
		s, known := state[key(e)]
		if !known || s.Again != "" && s.Again <= today {
			out[key(e)], buzz = Told{Told: today, Twice: known}, true
		}
	}
	return buzz, out
}

// Later is "In a week", once.
func Later(state map[string]Told, k, today string) map[string]Told {
	s, known := state[k]
	if !known || s.Twice || s.Again != "" {
		return state
	}
	out := maps.Clone(state)
	s.Again = day(today).AddDate(0, 0, 7).Format(time.DateOnly)
	out[k] = s
	return out
}

func say(d string) string { return day(d).Format("2 January") }

func action(label, kind string, args map[string]string) cards.Action {
	b, _ := json.Marshal(args)
	return cards.Action{Label: label, Kind: kind, Args: b}
}

// Cards are the cards that stand: one for each morning that told something, of what is still open of it.
func Cards(things []Thing, state map[string]Told, today string) []cards.Card {
	byDay := map[string][]Due{}
	for _, e := range Needs(things, today) {
		if s, ok := state[key(e)]; ok && s.Again == "" {
			byDay[s.Told] = append(byDay[s.Told], e)
		}
	}
	thing := func(id string) Thing {
		return things[slices.IndexFunc(things, func(t Thing) bool { return t.ID == id })]
	}
	out := []cards.Card{}
	for _, d := range slices.Sorted(maps.Keys(byDay)) {
		es := byDay[d]
		c := cards.Card{ID: "things:" + d, Kind: cards.KindMessage, Lane: cards.LaneNow, Source: "Things",
			Items: []cards.Item{}, Actions: []cards.Action{}, Untrusted: true, Alert: []string{"phone"}}
		open := "/things"
		if len(es) > 1 {
			names := []string{}
			for _, e := range es {
				if n := thing(e.ThingID).Name; !slices.Contains(names, n) {
					names = append(names, n)
				}
			}
			c.Title, c.Body = fmt.Sprintf("%d things need you", len(es)), strings.Join(names[:min(3, len(names))], ", ")
			if len(names) > 3 {
				c.Body += fmt.Sprintf(" and %d more", len(names)-3)
			}
		} else {
			e := es[0]
			t := thing(e.ThingID)
			open += "/" + t.ID
			switch e.Kind {
			case "warranty":
				receipt := "No receipt is saved."
				if slices.ContainsFunc(t.Files, func(f File) bool { return f.Kind == "receipt" && !f.Removed }) {
					receipt = "The receipt is saved."
				}
				from := ""
				if t.Shop != "" {
					from = ", from " + t.Shop
				}
				c.Title, c.Body = "Warranty ends "+say(e.Date), t.Name+from+". "+receipt
			case "job":
				c.Title, c.Body = t.Jobs[slices.IndexFunc(t.Jobs, func(j Job) bool { return j.ID == e.JobID })].Name, t.Name
				c.Actions = append(c.Actions, action("Done", "things.done", map[string]string{"thing": t.ID, "job": e.JobID, "due": e.Date}))
			case "lent":
				c.Title, c.Body = "Ask for it back", t.Name+", with "+t.Lent.To+" since "+say(t.Lent.Since)
				c.Actions = append(c.Actions, action("It is back", "things.back", map[string]string{"thing": t.ID}))
			}
			if !state[key(e)].Twice {
				c.Actions = append(c.Actions, action("In a week", "things.later", map[string]string{"key": key(e)}))
			}
		}
		c.Actions = append(c.Actions, action("See it", "open", map[string]string{"screen": open}))
		out = append(out, c)
	}
	return out
}

// NineAt is rule 15.
func NineAt(d string, zone *time.Location) time.Time {
	t := day(d)
	return time.Date(t.Year(), t.Month(), t.Day(), 9, 0, 0, 0, zone)
}

func (m *Module) today() string {
	return time.UnixMilli(m.now()).In(m.zone()).Format(time.DateOnly)
}

// reminders reads thing_reminders: what was told, and the newest row of each id.
func (m *Module) reminders() (map[string]Told, map[string]store.Change, error) {
	cs, err := m.s.Latest(tblReminders)
	if err != nil {
		return nil, nil, err
	}
	state, rows := map[string]Told{}, map[string]store.Change{}
	for _, c := range cs {
		rows[c.ID] = c
		if c.ID != morningRow && !strings.HasPrefix(c.ID, cardRow) {
			var t Told
			if json.Unmarshal(c.Data, &t) != nil {
				store.Skip(c) // one bad row never takes the rest down
				continue
			}
			state[c.ID] = t
		}
	}
	return state, rows, nil
}

func (m *Module) keepRow(rows map[string]store.Change, id string, v any, deleted bool) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = m.s.Add([]store.Change{{Table: tblReminders, ID: id, UpdatedAt: max(m.now(), rows[id].UpdatedAt+1), DeviceID: hubDevice, Data: b, Deleted: deleted}})
	return err
}

func (m *Module) keepState(rows map[string]store.Change, was, now map[string]Told) error {
	for _, k := range slices.Sorted(maps.Keys(now)) {
		if was[k] != now[k] {
			if err := m.keepRow(rows, k, now[k], false); err != nil {
				return err
			}
		}
	}
	return nil
}

// refresh makes the feeds show the cards that stand. A card is posted again only when its words change, so one that was
// swiped away stays away. Call it with m.mu held.
func (m *Module) refresh() error {
	if len(m.feeds) == 0 || m.zone == nil { // no day yet: Remind's first look shows them
		return nil
	}
	st, err := m.load()
	if err != nil {
		return err
	}
	state, rows, err := m.reminders()
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, c := range Cards(st.things, state, m.today()) {
		id := cardRow + c.ID
		want[id] = true
		b, err := json.Marshal(c)
		if err != nil {
			return err
		}
		if was, ok := rows[id]; ok && !was.Deleted && bytes.Equal(was.Data, b) {
			continue
		}
		shown := c
		shown.Ring = c.ID // one ring for the whole day's card; not in what is kept, or an update would show a swiped-away card again
		for _, f := range m.feeds {
			if err := f.Post(shown); err != nil {
				return err
			}
		}
		if err := m.keepRow(rows, id, c, false); err != nil {
			return err
		}
	}
	for id, r := range rows {
		if !strings.HasPrefix(id, cardRow) || r.Deleted || want[id] {
			continue
		}
		for _, f := range m.feeds {
			if err := f.Clear(strings.TrimPrefix(id, cardRow)); err != nil {
				return err
			}
		}
		if err := m.keepRow(rows, id, nil, true); err != nil {
			return err
		}
	}
	return nil
}

// tick runs the morning once a day from 09:00, also late when the hub was down then, and keeps the cards true.
func (m *Module) tick() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	today := m.today()
	state, rows, err := m.reminders()
	if err != nil {
		return err
	}
	var last string
	if r, ok := rows[morningRow]; ok {
		if err := json.Unmarshal(r.Data, &last); err != nil {
			return err
		}
	}
	if last < today && m.now() >= NineAt(today, m.zone()).UnixMilli() {
		st, err := m.load()
		if err != nil {
			return err
		}
		_, next := Morning(st.things, state, today)
		if err := m.keepState(rows, state, next); err != nil {
			return err
		}
		if err := m.keepRow(rows, morningRow, today, false); err != nil {
			return err
		}
	}
	return m.refresh()
}

// Feeds says where the cards go from now on.
func (m *Module) Feeds(feeds ...*feed.Feed) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.feeds = feeds
}

// Remind starts the reminders; days are zone's. It returns when ctx ends.
func (m *Module) Remind(ctx context.Context, zone func() *time.Location) {
	m.mu.Lock()
	m.zone = zone
	m.mu.Unlock()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if err := m.tick(); err != nil {
			log.Printf("things: remind: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// act runs one button of a card on the newest state.
func (m *Module) act(do func(st *state, today string) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.zone == nil {
		return errors.New("reminders are not running")
	}
	st, err := m.load()
	if err != nil {
		return err
	}
	if err := do(st, m.today()); err != nil {
		return err
	}
	if err := m.write(st); err != nil {
		return err
	}
	return m.refresh() // "later" changes no thing, so write did nothing
}

var errChanged = errors.New("changed elsewhere")

// change is a button on one live thing.
func (m *Module) change(id string, do func(t Thing, today string) (Thing, error)) error {
	return m.act(func(st *state, today string) error {
		i := slices.IndexFunc(st.things, func(t Thing) bool { return t.ID == id && t.Removed == nil })
		if i < 0 {
			return errChanged
		}
		next, err := do(st.things[i], today)
		if err == nil && !same(next, st.things[i]) {
			st.put(next)
		}
		return err
	})
}

// Register adds the three buttons of a reminder card.
func (m *Module) Register(reg *actions.Registry) {
	add := func(name string, run func(a map[string]string) error) {
		reg.Register(name, "hub", true, func(raw json.RawMessage) error {
			var a map[string]string
			if err := json.Unmarshal(raw, &a); err != nil {
				return errors.New("bad args")
			}
			return run(a)
		})
	}
	add("things.later", func(a map[string]string) error {
		return m.act(func(_ *state, today string) error {
			state, rows, err := m.reminders()
			if err != nil {
				return err
			}
			return m.keepState(rows, state, Later(state, a["key"], today))
		})
	})
	add("things.done", func(a map[string]string) error {
		return m.change(a["thing"], func(t Thing, today string) (Thing, error) {
			i := slices.IndexFunc(t.Jobs, func(j Job) bool { return j.ID == a["job"] })
			if i < 0 || !isDay(a["due"]) {
				return t, errChanged
			}
			j, ok := done(t.Jobs[i], a["due"], today, false)
			if !ok {
				return t, errChanged
			}
			t.Jobs = slices.Clone(t.Jobs)
			t.Jobs[i] = j
			return t, nil
		})
	})
	add("things.back", func(a map[string]string) error {
		return m.change(a["thing"], func(t Thing, _ string) (Thing, error) {
			t.Lent = nil
			return t, nil
		})
	})
}

// Door sends a card's things.* tap to acts and everything else to next. acts is an action door over the live store on
// both ports: the shadow's own door only logs. A house device is refused, and so is another person's thing.
func (m *Module) Door(who Who, acts, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/actions" {
			next.ServeHTTP(w, r)
			return
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, maxJSON+1))
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(b), r.Body))
		var body struct {
			Kind string
			Args struct{ Thing, Key string }
		}
		_ = json.Unmarshal(b, &body)
		if err != nil || !strings.HasPrefix(body.Kind, "things.") {
			next.ServeHTTP(w, r)
			return
		}
		c := who(r)
		if !MayOpen(c) {
			fail(http.StatusForbidden, "house").send(w)
			return
		}
		id := body.Args.Thing
		if parts := strings.Split(body.Args.Key, ":"); id == "" && len(parts) > 1 {
			id = parts[1]
		}
		st, err := m.load()
		if err != nil {
			log.Printf("things: door: %v", err)
			fail(http.StatusInternalServerError, "failed").send(w)
			return
		}
		if _, ok := st.find(c, id); !ok {
			notFound.send(w)
			return
		}
		acts.ServeHTTP(w, r)
	})
}
