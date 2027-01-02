package tasks

import (
	"encoding/json"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
)

// Due is one task still to do today, or left over from an earlier day (DaysLate above 0).
type Due struct {
	Title    string `json:"title"`
	Time     string `json:"time,omitempty"` // "HH:MM"
	DaysLate int    `json:"daysLate,omitempty"`
}

type task struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	Date       *string `json:"date"`
	Time       *string `json:"time"`
	Recurrence *string `json:"recurrence"`
	Done       bool    `json:"done"`
	ParentID   *string `json:"parentId"`
}

type span struct{ from, to time.Time }

// Today lists what the phone's Today shows as open, by the same rules (contract/tasks; battle-center Repo and TaskViews):
// the overdue ones first, the oldest on top, then today's by time, those without a time last. Sub-tasks are left out, and
// so are the ids in skip. raw is the tasks the caller may see; now carries the house's time zone.
func Today(s *store.Store, raw []json.RawMessage, now time.Time, skip map[string]bool) ([]Due, error) {
	rows := []task{}
	ids := map[string]bool{}
	for _, r := range raw {
		var t task
		if json.Unmarshal(r, &t) == nil && t.ID != "" && t.Title != "" { // one short row never stops the rest (contract/tasks rule 2)
			rows, ids[t.ID] = append(rows, t), true
		}
	}
	ends, err := dayEndsAt(s)
	if err != nil {
		return nil, err
	}
	dayOf := func(at time.Time) time.Time {
		at = at.In(now.Location())
		y, m, d := at.Date()
		if at.Hour() < ends {
			d--
		}
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	today := dayOf(now)
	ticked := map[string][]time.Time{}
	if err := each(s, completionsTable, func(c completion) {
		at := time.UnixMilli(c.At)
		if len(c.Local) >= 13 { // ticked on a trip: it counts for the day it was there; the hour is enough
			if l, err := time.ParseInLocation("2006-01-02T15", c.Local[:13], now.Location()); err == nil {
				at = l
			}
		}
		ticked[c.TaskID] = append(ticked[c.TaskID], dayOf(at))
	}); err != nil {
		return nil, err
	}
	pauses := []span{}
	if err := each(s, "pauses", func(p struct{ From, To string }) {
		if a, b := day(&p.From), day(&p.To); !a.IsZero() && !b.IsZero() {
			pauses = append(pauses, span{a, b})
		}
	}); err != nil {
		return nil, err
	}
	sort.Slice(pauses, func(i, j int) bool { return pauses[i].from.Before(pauses[j].from) })

	out := []Due{}
	for _, t := range rows {
		rec := rule("")
		if t.Recurrence != nil {
			rec = rule(*t.Recurrence)
		}
		if skip[t.ID] || t.ParentID != nil && ids[*t.ParentID] || slices.Contains(ticked[t.ID], today) || !rec.repeats() && t.Done {
			continue
		}
		d := day(t.Date)
		if d.IsZero() {
			d = today
		} else if rec.repeats() {
			if rec.times() == 0 { // done on or after its day: due on the next one (contract/tasks rule 6)
				last := time.Time{}
				for _, k := range ticked[t.ID] {
					last = maxDay(last, k)
				}
				if !last.Before(d) {
					d = rec.after(last)
				}
			}
			for _, p := range pauses {
				if last := maxDay(d, today); !d.After(p.to) && !p.from.After(last) {
					d = rec.firstFrom(p.to.AddDate(0, 0, 1))
				}
			}
			if n := rec.times(); n > 0 { // "3 times a week" is never overdue: due today while the week still wants ticks
				next, monday := today, today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
				seen := map[time.Time]bool{}
				for _, k := range ticked[t.ID] {
					if !k.Before(monday) && k.Before(monday.AddDate(0, 0, 7)) {
						seen[k] = true
					}
				}
				if len(seen) >= n {
					next = monday.AddDate(0, 0, 7)
				}
				d = maxDay(d, next)
			}
		}
		if d.After(today) {
			continue
		}
		row := Due{Title: t.Title, DaysLate: int(math.Round(today.Sub(d).Hours() / 24))}
		if t.Time != nil {
			row.Time = *t.Time
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.DaysLate != b.DaysLate {
			return a.DaysLate > b.DaysLate
		}
		return a.Time != b.Time && (b.Time == "" || a.Time != "" && a.Time < b.Time)
	})
	return out, nil
}

// each reads the live rows of a table, skipping one it cannot read.
func each[T any](s *store.Store, table string, f func(T)) error {
	cs, err := s.Latest(table)
	if err != nil {
		return err
	}
	for _, c := range cs {
		var v T
		if !c.Deleted && json.Unmarshal(c.Data, &v) == nil {
			f(v)
		}
	}
	return nil
}

// dayEndsAt is the shared setting of that name: hours after midnight, 0 to 5, that still belong to the day before.
func dayEndsAt(s *store.Store) (hours int, err error) {
	err = each(s, "prefs", func(p struct {
		ID    string          `json:"id"`
		Value json.RawMessage `json:"value"`
	}) {
		var n int
		if p.ID == "dayEndsAt" && json.Unmarshal(p.Value, &n) == nil && n >= 0 && n <= 5 {
			hours = n
		}
	})
	return hours, err
}

func day(text *string) time.Time {
	if text == nil {
		return time.Time{}
	}
	d, _ := time.Parse(time.DateOnly, *text)
	return d
}

func maxDay(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// rule is a recurrence code (contract/tasks, Recurrence). One it does not know reads as none.
type rule string

func (r rule) repeats() bool {
	kind, arg, _ := strings.Cut(string(r), ":")
	n, _ := strconv.Atoi(arg)
	switch kind {
	case "daily", "weekdays":
		return arg == ""
	case "weekly":
		for d := time.Sunday; d <= time.Saturday; d++ {
			if r.on(d) {
				return true
			}
		}
	case "every", "monthly", "times":
		return n > 0
	}
	return false
}

func (r rule) on(d time.Weekday) bool {
	days, _ := strings.CutPrefix(string(r), "weekly:")
	return slices.Contains(strings.Split(days, ","), strings.ToUpper(d.String()))
}

// times is N of "times:N", else 0.
func (r rule) times() int {
	n, _ := strconv.Atoi(strings.TrimPrefix(string(r), "times:"))
	return n
}

// after is the first due day after d.
func (r rule) after(d time.Time) time.Time {
	if arg, ok := strings.CutPrefix(string(r), "every:"); ok {
		n, _ := strconv.Atoi(arg)
		return d.AddDate(0, 0, n)
	}
	return r.firstFrom(d.AddDate(0, 0, 1))
}

// firstFrom is the first due day on or after d.
func (r rule) firstFrom(d time.Time) time.Time {
	kind, arg, _ := strings.Cut(string(r), ":")
	for i := 0; i < 62; i++ {
		x := d.AddDate(0, 0, i)
		switch kind {
		case "weekdays":
			if x.Weekday() == time.Saturday || x.Weekday() == time.Sunday {
				continue
			}
		case "weekly":
			if !r.on(x.Weekday()) {
				continue
			}
		case "monthly":
			n, _ := strconv.Atoi(arg)
			if last := time.Date(x.Year(), x.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day(); x.Day() != min(n, last) {
				continue
			}
		}
		return x
	}
	return d
}
