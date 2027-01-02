package workouts

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"sync"

	"github.com/tudy/tuditek-hub/core/store"
)

// setLog holds every set ever done, read once; after that only the rows that came since are read.
type setLog struct {
	mu   sync.Mutex
	s    *store.Store
	seq  int64
	n    int // rows taken in, which is their order
	held map[string]setRow
	list []Set // the sets that are not deleted, in the order of their newest rows; replaced, never changed
}

type setRow struct {
	c   store.Change // without its data
	set Set
	n   int
}

var logged setLog // a hub has one store; another store (a test, the shadow hub) starts it afresh

func (l *setLog) all(s *store.Store) ([]Set, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var cs []store.Change
	var seq int64
	var err error
	if l.s == s {
		cs, seq, err = s.Since(l.seq)
	}
	if l.s != s || seq < l.seq {
		if _, seq, err = s.Since(math.MaxInt64); err != nil { // before the rows: one written in between is only read twice
			return nil, err
		}
		cs, err = s.Latest("sets")
		l.s, l.n, l.held, l.list = s, 0, map[string]setRow{}, []Set{}
	}
	if err != nil {
		l.s = nil
		return nil, err
	}
	news := false
	for _, c := range cs {
		was, known := l.held[c.ID]
		if c.Table != "sets" || known && cmp.Or(cmp.Compare(c.UpdatedAt, was.c.UpdatedAt), cmp.Compare(c.DeviceID, was.c.DeviceID)) <= 0 {
			continue
		}
		var x Set
		if json.Unmarshal(c.Data, &x) != nil && !c.Deleted {
			store.Skip(c) // one bad row never takes the rest down
			continue
		}
		c.Data = nil
		l.n++
		l.held[c.ID], news = setRow{c, x, l.n}, true
	}
	l.seq = seq
	if news {
		rows := []setRow{}
		for _, r := range l.held {
			if !r.c.Deleted {
				rows = append(rows, r)
			}
		}
		slices.SortFunc(rows, func(a, b setRow) int { return a.n - b.n })
		l.list = make([]Set, len(rows))
		for i, r := range rows {
			l.list[i] = r.set
		}
	}
	return l.list, nil
}
