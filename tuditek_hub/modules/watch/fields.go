package watch

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/home"
	"github.com/tudy/tuditek-hub/modules/mode"
	"github.com/tudy/tuditek-hub/modules/routines"
)

// nextTask is the snapshot's next task (contract/watch "Snapshot"): the open task due soonest.
type nextTask struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	DueAt int64  `json:"dueAt"`
}

// weather is the snapshot's weather: the first weather entity of the Home Assistant mirror.
type weather struct {
	Temp    float64 `json:"temp"`
	Summary string  `json:"summary"`
}

// fill sets the snapshot fields the watch shows beyond the routine and the Now count. house may be nil (no Home
// Assistant token): then the weather is null and the home line counts no lights.
func fill(snap *snapshot, s *store.Store, house home.Source, now int64) error {
	var ents []mirror.Entity
	loc := time.UTC
	if house != nil {
		ents, _, _ = house.Entities()
		loc = house.TimeZone()
	}
	t, err := openTask(s)
	if err != nil {
		return err
	}
	snap.NextTask = t
	days, err := finishedDays(s)
	if err != nil {
		return err
	}
	snap.Streak.Days = streak(days, time.UnixMilli(now).In(loc))
	snap.Weather = firstWeather(ents)
	snap.Parcels.Count = 0 // deliveries are not built yet (ML2 sets this)
	m, _, err := mode.Current(s)
	if err != nil {
		return err
	}
	snap.Home.Summary = homeLine(ents, m)
	return nil
}

// openTask returns the open task with the soonest due time, or nil. A task is open while no completions row names
// it. Tasks without a due time are never next. The watch is a household device, so every task counts.
func openTask(s *store.Store) (*nextTask, error) {
	tasks, err := s.Latest("tasks")
	if err != nil {
		return nil, err
	}
	comps, err := s.Latest("completions")
	if err != nil {
		return nil, err
	}
	done := map[string]bool{}
	for _, c := range comps {
		var v struct {
			TaskID string `json:"taskId"`
		}
		if !c.Deleted && json.Unmarshal(c.Data, &v) == nil {
			done[v.TaskID] = true
		}
	}
	var best *nextTask
	for _, c := range tasks {
		if c.Deleted || done[c.ID] {
			continue
		}
		var v struct {
			Title string `json:"title"`
			Due   any    `json:"due"` // epoch ms; any other type means no due time
		}
		if err := json.Unmarshal(c.Data, &v); err != nil {
			return nil, fmt.Errorf("tasks %s: %w", c.ID, err)
		}
		due, ok := v.Due.(float64)
		if !ok {
			continue
		}
		if best == nil || int64(due) < best.DueAt {
			best = &nextTask{ID: c.ID, Title: v.Title, DueAt: int64(due)}
		}
	}
	return best, nil
}

// finishedDays is the set of dates (YYYY-MM-DD) on which a routine run finished and was not abandoned.
func finishedDays(s *store.Store) (map[string]bool, error) {
	runs, err := load[routines.Run](s, "runs")
	if err != nil {
		return nil, err
	}
	days := map[string]bool{}
	for _, r := range runs {
		if r.FinishedAt != nil && !r.Abandoned {
			days[r.Date] = true
		}
	}
	return days, nil
}

// streak counts the consecutive days ending today, or yesterday when today has no finished run yet.
func streak(days map[string]bool, today time.Time) int {
	d := today
	if !days[d.Format("2006-01-02")] {
		d = d.AddDate(0, 0, -1)
	}
	n := 0
	for days[d.Format("2006-01-02")] {
		n++
		d = d.AddDate(0, 0, -1)
	}
	return n
}

// firstWeather is the first weather.* entity (entities are sorted by id), or nil.
func firstWeather(ents []mirror.Entity) *weather {
	for _, e := range ents {
		if !strings.HasPrefix(e.EntityID, "weather.") {
			continue
		}
		temp, _ := e.Attributes["temperature"].(float64)
		return &weather{Temp: temp, Summary: e.State}
	}
	return nil
}

// homeLine is one line for the home summary, e.g. "3 lights on, Home".
func homeLine(ents []mirror.Entity, m string) string {
	on := 0
	for _, e := range ents {
		if strings.HasPrefix(e.EntityID, "light.") && e.State == "on" {
			on++
		}
	}
	word := "lights"
	if on == 1 {
		word = "light"
	}
	name := m
	if m != "" {
		name = strings.ToUpper(m[:1]) + m[1:]
	}
	return fmt.Sprintf("%d %s on, %s", on, word, name)
}
