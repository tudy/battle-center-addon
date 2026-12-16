package routines

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/store"
)

// logLimit caps the Log cards at the newest runs. shortcut: only the newest 50 finished runs are sent, upgrade to paging when the Log is searched.
const logLimit = 50

// Cards is the cards source of the routines module: today's routines, the run now, and finished runs in the Log.
func Cards(s *store.Store) cards.Source {
	return func(now time.Time) []cards.Card {
		sn, err := read(s)
		if err != nil {
			return nil // a read error leaves the module's cards out rather than blanking the screens
		}
		return cardsAt(sn, now)
	}
}

func cardsAt(sn snapshot, now time.Time) []cards.Card {
	out := []cards.Card{todayCard(sn, now)}
	if c := nowCard(sn, now); c != nil {
		out = append(out, *c)
	}
	return append(out, logCards(sn, now)...)
}

// todayCard lists the routines scheduled for today's weekday, earliest first, with their total minutes.
func todayCard(sn snapshot, now time.Time) cards.Card {
	type due struct {
		at   string
		item cards.Item
	}
	var dues []due
	day := isoDay(now)
	for _, r := range sn.routines {
		total := 0
		for _, st := range sn.stepsFor(r.ID) {
			total += st.Seconds
		}
		for _, sc := range sn.schedulesFor(r.ID) {
			if hasDay(sc.Days, day) {
				dues = append(dues, due{sc.Time, cards.Item{Label: sc.Time + "  " + r.Name, Value: fmt.Sprintf("%d min", total/60)}})
			}
		}
	}
	sort.SliceStable(dues, func(i, j int) bool { return dues[i].at < dues[j].at })
	c := cards.Card{ID: "routines-today", Kind: cards.KindList, Lane: cards.LaneToday, Title: "Routines today", UpdatedAt: now.UnixMilli()}
	for _, d := range dues {
		c.Items = append(c.Items, d.item)
	}
	if len(c.Items) == 0 {
		c.Body = "Nothing scheduled today"
	}
	return c
}

// nowCard is a control card for the current run: time left in this step, ahead or behind the leave-by, and the ETA.
// It is in the today lane so that a run in progress never notifies.
func nowCard(sn snapshot, now time.Time) *cards.Card {
	cur := currentAt(sn, now.UnixMilli())
	if cur == nil {
		return nil
	}
	name := cur.RoutineID
	if r, ok := sn.routine(cur.RoutineID); ok {
		name = r.Name
	}
	body := []string{left(cur.RemainingSeconds)}
	if cur.SlackSeconds != nil {
		body = append(body, ahead(*cur.SlackSeconds))
	}
	body = append(body, "ETA "+time.UnixMilli(cur.EtaAt).In(now.Location()).Format("15:04"))
	return &cards.Card{ID: "routine-now", Kind: cards.KindControl, Lane: cards.LaneToday, Title: name,
		Body: strings.Join(body, " · "), UpdatedAt: now.UnixMilli()}
}

// logCards has one card per finished, not abandoned run: its planned seconds against the actual ones.
func logCards(sn snapshot, now time.Time) []cards.Card {
	var runs []Run
	for _, r := range sn.runs {
		if r.FinishedAt != nil && !r.Abandoned {
			runs = append(runs, r)
		}
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].StartedAt > runs[j].StartedAt })
	if len(runs) > logLimit {
		runs = runs[:logLimit]
	}
	out := []cards.Card{}
	for _, r := range runs {
		name := r.RoutineID
		if rt, ok := sn.routine(r.RoutineID); ok {
			name = rt.Name
		}
		out = append(out, cards.Card{ID: "routine-run-" + r.ID, Kind: cards.KindList, Lane: cards.LaneLog,
			Title: name + " · " + r.Date, UpdatedAt: *r.FinishedAt,
			Items: []cards.Item{
				{Label: "Planned", Value: mmss(plannedFor(sn, r))},
				{Label: "Actual", Value: mmss(secondsBetween(r.StartedAt, *r.FinishedAt))},
			}})
	}
	return out
}

// plannedFor is the run's fitted plan: the steps kept for its available time, as currentAt fits them.
// shortcut: repeats currentAt's available-time rule, move both into one helper when module.go is next changed.
func plannedFor(sn snapshot, r Run) int {
	steps := sn.stepsFor(r.RoutineID)
	avail := 0
	for _, st := range steps {
		avail += st.Seconds
	}
	if r.AvailableSeconds != nil {
		avail = *r.AvailableSeconds
	} else if r.LeaveByAt != nil {
		avail = secondsBetween(r.StartedAt, *r.LeaveByAt)
	}
	total := 0
	for _, f := range Fit(steps, avail).Steps {
		if !f.Dropped {
			total += f.Seconds
		}
	}
	return total
}

func isoDay(t time.Time) int {
	if d := int(t.Weekday()); d != 0 {
		return d
	}
	return 7
}

func hasDay(days []int, day int) bool {
	for _, d := range days {
		if d == day {
			return true
		}
	}
	return false
}

// mmss is whole seconds as minutes:seconds, e.g. 252 -> "4:12". Callers pass seconds of zero or more.
func mmss(sec int) string { return fmt.Sprintf("%d:%02d", sec/60, sec%60) }

func left(sec int) string {
	if sec < 0 {
		return mmss(-sec) + " over"
	}
	return mmss(sec) + " left"
}

func ahead(slack int) string {
	if slack < 0 {
		return mmss(-slack) + " behind"
	}
	return "+" + mmss(slack) + " ahead"
}
