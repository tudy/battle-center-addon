package watch

import (
	"encoding/json"
	"fmt"
	"strconv"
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

// light is one Home block: a light's name and whether it is on (contract/watch v8).
type light struct {
	Name string `json:"name"`
	On   bool   `json:"on"`
}

// sleep is last night's sleep from the phone's Health Connect sensors, in whole minutes (contract/watch v8).
type sleep struct {
	Minutes int `json:"minutes"`
	Deep    int `json:"deep"`
	Light   int `json:"light"`
	Rem     int `json:"rem"`
}

// calendar is the next calendar item; At is its start, epoch ms (contract/watch v8).
type calendar struct {
	Title string `json:"title"`
	At    int64  `json:"at"`
}

// alarm is the next phone alarm, epoch ms (contract/watch v8).
type alarm struct {
	At int64 `json:"at"`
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
	done, err := doneToday(s, time.UnixMilli(now).In(loc))
	if err != nil {
		return err
	}
	snap.Now.Done = done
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
	snap.Home.Lights = lights(ents)
	snap.Sleep = lastSleep(ents)
	snap.Calendar = nextCalendar(ents, now, loc)
	snap.Alarm = nextAlarm(ents, now)
	return nil
}

// doneToday counts the feed items dealt with since midnight in the hub's zone (the Today bar's filled part).
// shortcut: an item dealt with and then posted again still counts as done; read item versions if the bar looks off.
func doneToday(s *store.Store, today time.Time) (int, error) {
	rows, err := s.Latest("feed_done")
	if err != nil {
		return 0, err
	}
	midnight := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, today.Location()).UnixMilli()
	n := 0
	for _, r := range rows {
		if !r.Deleted && r.UpdatedAt >= midnight {
			n++
		}
	}
	return n, nil
}

// maxLights is how many Home blocks the board has.
const maxLights = 6

// lights is the first maxLights light.* entities (by entity id), named by friendly_name, else the id after "light.".
func lights(ents []mirror.Entity) []light {
	out := []light{}
	for _, e := range ents {
		if !strings.HasPrefix(e.EntityID, "light.") || len(out) == maxLights {
			continue
		}
		name, _ := e.Attributes["friendly_name"].(string)
		if name == "" {
			name = strings.TrimPrefix(e.EntityID, "light.")
		}
		out = append(out, light{Name: cut(name), On: e.State == "on"})
	}
	return out
}

// minutes reads a duration sensor as whole minutes from its unit (min by default, h or s); false if not a number.
func minutes(e mirror.Entity) (int, bool) {
	v, err := strconv.ParseFloat(e.State, 64)
	if err != nil {
		return 0, false
	}
	switch u, _ := e.Attributes["unit_of_measurement"].(string); u {
	case "h":
		v *= 60
	case "s":
		v /= 60
	}
	return int(v), true
}

// lastSleep reads sensor.<device>_sleep_duration and its _deep_, _light_ and _rem_sleep_duration from the device
// with the longest sleep (the wall tablet reports none), or nil when no device has a number.
func lastSleep(ents []mirror.Entity) *sleep {
	by := map[string]mirror.Entity{}
	for _, e := range ents {
		by[e.EntityID] = e
	}
	var best *sleep
	for _, e := range ents { // in id order, so a tie keeps the first device
		id := e.EntityID
		dev, ok := strings.CutSuffix(id, "_sleep_duration")
		if !ok || !strings.HasPrefix(id, "sensor.") || strings.HasSuffix(dev, "_deep") || strings.HasSuffix(dev, "_light") || strings.HasSuffix(dev, "_rem") || strings.HasSuffix(dev, "_unspecified") {
			continue
		}
		total, ok := minutes(e)
		if !ok || total <= 0 || (best != nil && total <= best.Minutes) {
			continue
		}
		stage := func(name string) int { n, _ := minutes(by[dev+"_"+name+"_sleep_duration"]); return n }
		best = &sleep{Minutes: total, Deep: stage("deep"), Light: stage("light"), Rem: stage("rem")}
	}
	return best
}

// nextCalendar is the calendar.* item that has not ended, with the earliest start (start_time and end_time are
// "YYYY-MM-DD HH:MM:SS" in the hub's zone), or nil.
func nextCalendar(ents []mirror.Entity, now int64, loc *time.Location) *calendar {
	at := func(e mirror.Entity, key string) (int64, bool) {
		s, _ := e.Attributes[key].(string)
		t, err := time.ParseInLocation("2006-01-02 15:04:05", s, loc)
		return t.UnixMilli(), err == nil
	}
	var best *calendar
	for _, e := range ents {
		if !strings.HasPrefix(e.EntityID, "calendar.") {
			continue
		}
		start, ok := at(e, "start_time")
		if !ok {
			continue
		}
		end, ok := at(e, "end_time")
		if (ok && end <= now) || (!ok && start < now) || (best != nil && start >= best.At) {
			continue
		}
		title, _ := e.Attributes["message"].(string)
		best = &calendar{Title: cut(title), At: start}
	}
	return best
}

// nextAlarm is the earliest sensor.*_next_alarm (an RFC 3339 time) at or after now, or nil.
func nextAlarm(ents []mirror.Entity, now int64) *alarm {
	var best *alarm
	for _, e := range ents {
		if !strings.HasPrefix(e.EntityID, "sensor.") || !strings.HasSuffix(e.EntityID, "_next_alarm") {
			continue
		}
		t, err := time.Parse(time.RFC3339, e.State)
		if err != nil || t.UnixMilli() < now || (best != nil && t.UnixMilli() >= best.At) {
			continue
		}
		best = &alarm{At: t.UnixMilli()}
	}
	return best
}

// conditionWords names Home Assistant's weather conditions for the watch; any other state is its own words.
var conditionWords = map[string]string{
	"clear-night": "Clear", "cloudy": "Cloudy", "exceptional": "Extreme weather", "fog": "Fog", "hail": "Hail",
	"lightning": "Thunder", "lightning-rainy": "Thunder and rain", "partlycloudy": "Partly cloudy", "pouring": "Heavy rain",
	"rainy": "Rain", "snowy": "Snow", "snowy-rainy": "Sleet", "sunny": "Sunny", "windy": "Windy", "windy-variant": "Windy",
}

// conditionWord is the weather condition as words: "partlycloudy" is "Partly cloudy".
func conditionWord(state string) string {
	if w, ok := conditionWords[state]; ok {
		return w
	}
	return actionLabel(strings.ReplaceAll(state, "-", " "))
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
		return &weather{Temp: temp, Summary: conditionWord(e.State)}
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
