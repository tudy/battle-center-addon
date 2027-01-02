package routines

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// cases mirrors contract/routines/cases.json, the suite every copy of the rules must pass.
type cases struct {
	Fit []struct {
		Name      string    `json:"name"`
		Steps     []Step    `json:"steps"`
		Available int       `json:"available"`
		Expect    FitResult `json:"expect"`
	} `json:"fit"`
	Remaining []struct {
		Name          string `json:"name"`
		Planned       int    `json:"planned"`
		Extra         int    `json:"extra"`
		StepStartedAt int64  `json:"stepStartedAt"`
		PausedSeconds int    `json:"pausedSeconds"`
		PausedAt      *int64 `json:"pausedAt"`
		Now           int64  `json:"now"`
		Expect        int    `json:"expect"`
	} `json:"remaining"`
	Slack []struct {
		Name             string `json:"name"`
		LeaveByAt        int64  `json:"leaveByAt"`
		Now              int64  `json:"now"`
		RemainingSeconds int    `json:"remainingSeconds"`
		RestSeconds      int    `json:"restSeconds"`
		Expect           int    `json:"expect"`
	} `json:"slack"`
	ETA []struct {
		Name             string `json:"name"`
		Now              int64  `json:"now"`
		RemainingSeconds int    `json:"remainingSeconds"`
		RestSeconds      int    `json:"restSeconds"`
		Expect           int64  `json:"expect"`
	} `json:"eta"`
	Play []struct {
		Name      string     `json:"name"`
		Steps     []Step     `json:"steps"`
		Available *int       `json:"available"` // set: play what Fit keeps
		Events    []Event    `json:"events"`
		Expect    PlayResult `json:"expect"`
	} `json:"play"`
	Order []struct {
		Name     string   `json:"name"`
		Steps    []Step   `json:"steps"`
		LaterIDs []string `json:"laterIds"`
		Expect   []string `json:"expect"`
	} `json:"order"`
	Learn []struct {
		Name    string    `json:"name"`
		Planned int       `json:"planned"`
		History []StepRun `json:"history"`
		Expect  *int      `json:"expect"`
	} `json:"learn"`
	Stale []struct {
		Name       string `json:"name"`
		IssuedAt   int64  `json:"issuedAt"`
		ReceivedAt int64  `json:"receivedAt"`
		Expect     bool   `json:"expect"`
	} `json:"stale"`
	Press []struct {
		Name   string    `json:"name"`
		Steps  []Step    `json:"steps"`
		Run    Run       `json:"run"`
		Over   []StepRun `json:"over"`
		Press  Press     `json:"press"`
		Expect *struct {
			Run      Run      `json:"run"`
			StepRun  *StepRun `json:"stepRun"`
			Reopened *string  `json:"reopened"`
		} `json:"expect"`
	} `json:"press"`
}

func loadCases(t *testing.T) cases {
	t.Helper()
	raw, err := os.ReadFile("../../contract/routines/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c cases
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRulesPassSharedCases(t *testing.T) {
	c := loadCases(t)
	for _, k := range c.Fit {
		t.Run("fit/"+k.Name, func(t *testing.T) {
			if got := Fit(k.Steps, k.Available); !reflect.DeepEqual(got, k.Expect) {
				t.Errorf("got %+v, want %+v", got, k.Expect)
			}
		})
	}
	for _, k := range c.Remaining {
		t.Run("remaining/"+k.Name, func(t *testing.T) {
			if got := Remaining(k.Planned, k.Extra, k.StepStartedAt, k.PausedSeconds, k.PausedAt, k.Now); got != k.Expect {
				t.Errorf("got %d, want %d", got, k.Expect)
			}
		})
	}
	for _, k := range c.Press {
		t.Run("press/"+k.Name, func(t *testing.T) {
			over := map[string]StepRun{}
			for _, o := range k.Over {
				over[o.StepID] = o
			}
			run, closed, reopened, ok := Apply(k.Run, k.Steps, over, k.Press)
			if k.Expect == nil {
				if ok {
					t.Errorf("got %+v, want nothing changed", run)
				}
				return
			}
			if closed != nil {
				closed.ID = "" // runId:stepId, which the cases leave out
			}
			want := ""
			if k.Expect.Reopened != nil {
				want = *k.Expect.Reopened
			}
			if !ok || !reflect.DeepEqual(run, k.Expect.Run) || !reflect.DeepEqual(closed, k.Expect.StepRun) || reopened != want {
				t.Errorf("got %+v %+v %q, want %+v %+v %q", run, closed, reopened, k.Expect.Run, k.Expect.StepRun, want)
			}
		})
	}
	for _, k := range c.Slack {
		t.Run("slack/"+k.Name, func(t *testing.T) {
			if got := Slack(k.LeaveByAt, k.Now, k.RemainingSeconds, k.RestSeconds); got != k.Expect {
				t.Errorf("got %d, want %d", got, k.Expect)
			}
		})
	}
	for _, k := range c.ETA {
		t.Run("eta/"+k.Name, func(t *testing.T) {
			if got := ETA(k.Now, k.RemainingSeconds, k.RestSeconds); got != k.Expect {
				t.Errorf("got %d, want %d", got, k.Expect)
			}
		})
	}
	for _, k := range c.Play {
		t.Run("play/"+k.Name, func(t *testing.T) {
			steps := k.Steps
			if k.Available != nil {
				steps = keptPlan(snapshot{steps: k.Steps}, &Run{AvailableSeconds: k.Available})
			}
			if got := Play(steps, k.Events); !reflect.DeepEqual(got, k.Expect) {
				t.Errorf("got %+v, want %+v", got, k.Expect)
			}
		})
	}
	for _, k := range c.Order {
		t.Run("order/"+k.Name, func(t *testing.T) {
			got := []string{}
			for _, st := range Order(k.Steps, k.LaterIDs) {
				got = append(got, st.ID)
			}
			if !reflect.DeepEqual(got, k.Expect) {
				t.Errorf("got %v, want %v", got, k.Expect)
			}
		})
	}
	for _, k := range c.Learn {
		t.Run("learn/"+k.Name, func(t *testing.T) {
			got := Learn(k.Planned, k.History)
			if !reflect.DeepEqual(got, k.Expect) {
				t.Errorf("got %v, want %v", got, k.Expect)
			}
		})
	}
	for _, k := range c.Stale {
		t.Run("stale/"+k.Name, func(t *testing.T) {
			if got := Stale(k.IssuedAt, k.ReceivedAt); got != k.Expect {
				t.Errorf("got %v, want %v", got, k.Expect)
			}
		})
	}
}

// A done while paused must count the paused span out, as rule 2 says (the reference check passes null here).
func TestDoneWhilePausedLeavesPauseOut(t *testing.T) {
	steps := []Step{{ID: "s1", Seconds: 60}}
	got := Play(steps, []Event{
		{Type: "start", At: 0},
		{Type: "pause", At: 20000},
		{Type: "done", At: 50000},
	})
	if a := got.StepRuns[0].ActualSeconds; a != 20 {
		t.Errorf("actualSeconds = %d, want 20", a)
	}
}
