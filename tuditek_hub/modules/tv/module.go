// Package tv gives the TV its one answer (contract/tv): the routine that runs, its workout, today's tasks and the weather outside.
// It holds no data and no rules of its own: the run is the routines module's, the workout the workouts module's, the tasks the tasks module's.
package tv

import (
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	hubsync "github.com/tudy/tuditek-hub/core/sync"
	"github.com/tudy/tuditek-hub/modules/routines"
	"github.com/tudy/tuditek-hub/modules/tasks"
	"github.com/tudy/tuditek-hub/modules/workouts"
)

const path = "/v1/tv/routine"

// House is what the answer reads of the house: the Home Assistant mirror.
type House interface {
	Entities() ([]mirror.Entity, bool, int64)
	TimeZone() *time.Location
}

// Weather is the sky outside. Condition is Home Assistant's own word for it ("snowy").
type Weather struct {
	Temperature float64  `json:"temperature"`
	Feels       *float64 `json:"feels"`
	Condition   string   `json:"condition"`
}

// Answer is GET /v1/tv/routine.
type Answer struct {
	Now     int64             `json:"now"` // the hub's clock, so a TV whose clock is off still counts right
	Run     *routines.Showing `json:"run"`
	Tasks   []tasks.Due       `json:"tasks"`
	Weather *Weather          `json:"weather"`
	Workout *Workout          `json:"workout"`
}

// Workout is the run's workout while its step runs or is still to come: contract/workouts' answer, and what only a display needs.
type Workout struct {
	*workouts.Answer
	Seconds int   `json:"seconds"` // the step's planned length
	UpAt    int64 `json:"upAt"`    // when the step started, or is expected to
	AtHome  *bool `json:"atHome"`  // nil when it can't be told
	ahead   int   // planned seconds of the steps between the running one and it
}

// Routes serves GET /v1/tv/routine behind the hub's door. who says whose tasks the caller may see, as in GET /v1/tasks.
func Routes(mux *http.ServeMux, s *store.Store, h House, who func(*http.Request) hubsync.Viewer) {
	// The TV asks every second. Nothing in the run or the tasks changes without a new row or a new minute, so they are read once for each.
	type key struct {
		seq, minute int64
		who         hubsync.Viewer
	}
	var (
		mu   sync.Mutex
		at   key
		last Answer
	)
	answer := func(v hubsync.Viewer, now time.Time) (Answer, error) {
		mu.Lock()
		defer mu.Unlock()
		_, seq, err := s.Since(math.MaxInt64) // no rows, only the newest seq
		if err != nil {
			return Answer{}, err
		}
		if k := (key{seq, now.Unix() / 60, v}); k != at {
			a, err := read(s, v, now)
			if err != nil {
				return Answer{}, err
			}
			at, last = k, a
		}
		a := last
		a.Now, a.Weather = now.UnixMilli(), outside(h)
		if a.Workout != nil {
			a.Workout = a.Workout.at(a.Now, a.Run, h)
		}
		return a, nil
	}
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		a, err := answer(who(r), time.Now().In(h.TimeZone()))
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(a)
	})
}

func read(s *store.Store, v hubsync.Viewer, now time.Time) (Answer, error) {
	run, err := routines.Show(s, now)
	if err != nil {
		return Answer{}, err
	}
	raw, err := s.Tasks()
	if err != nil {
		return Answer{}, err
	}
	own, err := routines.TaskIDs(s) // a routine's own habit is not a task of the day
	if err != nil {
		return Answer{}, err
	}
	due, err := tasks.Today(s, hubsync.VisibleTasks(v, raw), now, own)
	if err != nil {
		return Answer{}, err
	}
	w, err := workout(s, run, now.UnixMilli())
	return Answer{Run: run, Tasks: due, Workout: w}, err
}

// workout is the run's workout as far as it only changes with a new row; at adds the rest.
func workout(s *store.Store, run *routines.Showing, now int64) (*Workout, error) {
	if run == nil {
		return nil, nil
	}
	a, _, err := workouts.ForRun(s, run.ID, now)
	if a == nil || err != nil {
		return nil, err
	}
	left, _, _, err := routines.StepsLeft(s, run.ID)
	if err != nil {
		return nil, err
	}
	w := &Workout{Answer: a}
	for i, st := range left {
		if st.ID == a.StepID {
			w.Seconds = st.Seconds
			break
		}
		if i > 0 {
			w.ahead += st.Seconds
		}
	}
	return w, nil
}

// at is a copy of the kept workout as it is at now: a rest that is over is gone, and a late or paused step moves the time it is up.
func (w Workout) at(now int64, run *routines.Showing, h House) *Workout {
	w.UpAt, w.AtHome = run.StepStartedAt, atHome(h)
	if !w.Running {
		left := routines.Remaining(run.Steps[run.At].Seconds, run.ExtraSeconds, run.StepStartedAt, run.PausedSeconds, run.PausedAt, now)
		w.UpAt = routines.ETA(now, left, w.ahead)
	}
	if w.Rest != nil && now >= w.Rest.EndsAt {
		a := *w.Answer
		a.Rest, w.Answer = nil, &a
	}
	return &w
}

// atHome says whether Home Assistant's person is at home, or nil when it can't be told. A run doesn't say whose it is,
// so with several persons it is told only when they are all at home or all away.
func atHome(h House) *bool {
	ents, stale, _ := h.Entities()
	var home []bool
	for _, e := range ents {
		if !strings.HasPrefix(e.EntityID, "person.") {
			continue
		}
		if e.State == "unknown" || e.State == "unavailable" {
			return nil
		}
		home = append(home, e.State == "home")
	}
	if stale || len(home) == 0 || slices.Contains(home, !home[0]) {
		return nil
	}
	return &home[0]
}

// Open lets a page from another place ask for the TV's answer: the TV's app is a file on the TV, not a page of the hub.
// It opens no data: the answer itself still needs a device key.
func Open(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == path || r.URL.Path == "/v1/live" { // its data, and the line that says it changed
			w.Header().Set("Access-Control-Allow-Origin", "*")
			if r.Method == http.MethodOptions {
				w.Header().Set("Access-Control-Allow-Headers", "Authorization")
				w.Header().Set("Access-Control-Max-Age", "86400")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// outside reads the weather entity, or nil when there is none.
func outside(h House) *Weather {
	ents, _, _ := h.Entities()
	for _, e := range ents {
		if e.EntityID != "weather.home" {
			continue
		}
		num := func(k string) (float64, bool) { v, ok := e.Attributes[k].(float64); return v, ok }
		t, ok := num("temperature")
		if !ok {
			return nil
		}
		w := &Weather{Temperature: t, Condition: e.State}
		if f, ok := num("apparent_temperature"); ok {
			w.Feels = &f
		} else if u, _ := e.Attributes["temperature_unit"].(string); u == "" || u == "°C" {
			wind, okW := num("wind_speed")
			wu, _ := e.Attributes["wind_speed_unit"].(string)
			dew, okD := num("dew_point")
			w.Feels = feels(t, wind, okW && (wu == "" || wu == "km/h"), dew, okD)
		}
		return w
	}
	return nil
}

// feels is Environment Canada's wind chill (cold and wind) or humidex (warm and damp), in °C and km/h; nil when it can't be told.
func feels(t, wind float64, okWind bool, dew float64, okDew bool) *float64 {
	f := t
	switch {
	case t <= 10 && !okWind, t >= 20 && !okDew:
		return nil
	case t <= 10 && wind >= 5:
		p := math.Pow(wind, .16)
		f = 13.12 + .6215*t - 11.37*p + .3965*t*p
	case t >= 20:
		f = math.Max(t, t+.5555*(6.11*math.Exp(5417.7530*(1/273.16-1/(273.15+dew)))-10))
	}
	return &f
}
