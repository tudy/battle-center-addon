package sync

import (
	"errors"
	"fmt"
	"net/http"
	gosync "sync"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
)

// clientTables are the only tables a device may write through POST /v1/changes: the rows the apps make themselves
// (contract/tasks, routines, workouts, triggers, boards). Every other table is the hub's own and refused, so a new
// module's table is shut until it is named here. An app that gets a new synced table needs the hub that names it first.
var clientTables = map[string]bool{
	"tasks": true, "completions": true, "excuses": true, "pauses": true, "lists": true, "prefs": true,
	"routines": true, "steps": true, "schedules": true, "routine_starts": true, "runs": true, "step_runs": true,
	"workout_days": true, "exercises": true, "workouts": true, "sets": true, "workout_plans": true,
	"boards": true, "board_columns": true, "board_rows": true,
	"triggers": true,
}

// ClientTable says whether table is one the apps hold: the live line names a change to it.
func ClientTable(table string) bool { return clientTables[table] }

// notForHouse are the client tables a house device (linked to nobody while the home has people) may not write: a sticker
// decides what a tap on somebody's phone does. The rest stays open, because the wall tablet sends every other table again
// after a hub change, and a PC that is not linked yet edits routines and boards.
var notForHouse = map[string]bool{"triggers": true}

// was403 and the things tables were shut before the list above, and answer as their contracts say.
var was403 = map[string]bool{"pc_queue": true, "source_cards": true}

// mayWrite is 0 when v may write table, else the status and the reason.
// 422, not 403: the app lays a 422 row aside, but stops its whole sync on a 403. The tables shut before VF7 keep their 403.
func (v Viewer) mayWrite(table string) (int, error) {
	switch {
	case LiveOnly(table) || was403[table]:
		return http.StatusForbidden, errors.New(table + " is written only by the hub")
	case !clientTables[table]:
		return http.StatusUnprocessableEntity, errors.New(table + " is written only by the hub")
	case v.House && notForHouse[table]:
		return http.StatusUnprocessableEntity, errors.New(table + " is not written by a house device")
	}
	return 0, nil
}

// clockSlack is how far a device's clock may run ahead, and how long a second write in one millisecond is told from an old
// row sent again.
const clockSlack = 2 * time.Minute

var (
	now      = time.Now   // tests move it
	settling gosync.Mutex // look and write are one step, for both ports
)

// placer gives each change of a batch a place of its own. Use it with settling held.
type placer struct {
	s     *store.Store
	t     time.Time
	batch map[place]store.Change
}

type place struct {
	table, id, device string
	at                int64
}

func newPlacer(s *store.Store) *placer { return &placer{s, now(), map[place]store.Change{}} }

// clock is c's time. A stamp from a clock that runs ahead becomes the hub's own time, so it cannot beat later changes.
func (p *placer) clock(c store.Change) (int64, error) {
	if c.UpdatedAt < 0 {
		return 0, BadRequest(fmt.Errorf("%s %s: updatedAt is before 1970", c.Table, c.ID))
	}
	if c.UpdatedAt > p.t.Add(clockSlack).UnixMilli() {
		return p.t.UnixMilli(), nil
	}
	return c.UpdatedAt, nil
}

// place looks at c's clock, and keeps two different changes with the same row, device and millisecond both, in the order they came.
// shortcut: two such changes sent apart and more than clockSlack after they were made still keep only the first, because
// that is also what an older copy of a row sent again looks like; upgrade when a device numbers its changes.
func (p *placer) place(c store.Change) (store.Change, error) {
	var err error
	if c.UpdatedAt, err = p.clock(c); err != nil {
		return c, err
	}
	look := c.UpdatedAt > p.t.Add(-clockSlack).UnixMilli()
	for {
		was, taken := p.batch[place{c.Table, c.ID, c.DeviceID, c.UpdatedAt}]
		if !taken && look {
			if was, taken, err = p.s.At(c); err != nil {
				return c, err
			}
		}
		if !taken || same(was, c) {
			break
		}
		c.UpdatedAt++
		look = true
	}
	p.batch[place{c.Table, c.ID, c.DeviceID, c.UpdatedAt}] = c
	return c, nil
}

// add stores a batch, each change in its place. Call it with settling held.
func add(s *store.Store, cs []store.Change) (int64, error) {
	p := newPlacer(s)
	for i, c := range cs {
		var err error
		if cs[i], err = p.place(c); err != nil {
			return 0, err
		}
	}
	return s.Add(cs)
}

func same(a, b store.Change) bool { return a.Deleted == b.Deleted && text(a) == text(b) }

// text is the data as the store keeps it.
func text(c store.Change) string {
	if len(c.Data) == 0 {
		return "null"
	}
	return string(c.Data)
}
