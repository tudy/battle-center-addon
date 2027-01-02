// Package tasks holds the tasks module's rules: a tick of a task is a completions row, and a task may carry
// end actions that run through the door when a fresh tick arrives.
package tasks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sync"
)

const (
	completionsTable = "completions"
)

// completion is the data of a completions row. At is epoch milliseconds, set by whoever ticked the task.
type completion struct {
	TaskID string `json:"taskId"`
	At     int64  `json:"at"`
	Local  string `json:"local,omitempty"` // the clock where it was ticked (contract/tasks rule 9)
}

// What a device sends must be readable by the code here (VF14). The fields are contract/tasks' own; the rest of a row is not looked at.
func init() {
	sync.Shape[task]("tasks")
	sync.Shape[completion](completionsTable)
	type names struct {
		ID, Name, TaskID, Day, From, To, Color string
	}
	for _, table := range []string{"excuses", "pauses", "lists", "prefs"} {
		sync.Shape[names](table)
	}
}

type action struct {
	Phase string          `json:"phase"`
	Kind  string          `json:"kind"`
	Args  json.RawMessage `json:"args"`
}

// Complete records a tick under id (runId:stepId:task). A repeat id adds nothing; it reports whether it added a row.
func Complete(s *store.Store, id string, c completion, device string) (bool, error) {
	seen, err := s.Seen(completionsTable, id, 0)
	if err != nil || seen {
		return false, err
	}
	data, err := json.Marshal(c)
	if err != nil {
		return false, err
	}
	_, err = s.Add([]store.Change{{Table: completionsTable, ID: id, UpdatedAt: c.At, DeviceID: device, Data: data}})
	return err == nil, err
}

// RunEnd runs the end actions of the task a completion ticks, each with key "{completionId}:{index}". The door
// refuses an action whose tick is over 120 s old (logged as stale, never run) and one whose key ran (duplicate).
func RunEnd(s *store.Store, d *actions.Door, id string, c completion) error {
	ts, err := s.Tasks()
	if err != nil {
		return err
	}
	for _, raw := range ts {
		var t struct {
			ID      string   `json:"id"`
			Actions []action `json:"actions"`
		}
		if json.Unmarshal(raw, &t) != nil || t.ID != c.TaskID {
			continue
		}
		for i, a := range t.Actions {
			if a.Phase != "end" {
				continue
			}
			if _, err := d.Submit(fmt.Sprintf("%s:%d", id, i), a.Kind, a.Args, c.At, "hub"); err != nil {
				return err
			}
		}
		return nil
	}
	return nil
}

// Tick ticks a task under id for another module; it reports whether the tick is new. Ticked then does what the task does when done.
func Tick(s *store.Store, id, taskID string, at int64, device string) (bool, error) {
	return Complete(s, id, completion{TaskID: taskID, At: at}, device)
}

// Ticked runs the end actions of the task that a tick made on the hub itself ticks. Watch does it for the ticks of devices.
func Ticked(s *store.Store, d *actions.Door, id, taskID string, at int64) error {
	return RunEnd(s, d, id, completion{TaskID: taskID, At: at})
}

// Register adds task.complete to the door. It is safe (not desk-only): a phone or the web view may tick a task.
// Its args are {id, taskId}; the id is the runId:stepId:task that the step gives.
func Register(reg *actions.Registry, s *store.Store) {
	reg.Register("task.complete", "hub", true, func(args json.RawMessage) error {
		var a struct {
			ID     string `json:"id"`
			TaskID string `json:"taskId"`
		}
		if err := json.Unmarshal(args, &a); err != nil || a.ID == "" || a.TaskID == "" {
			return errors.New("task.complete needs id and taskId")
		}
		// End actions run after the door answers, in Watch: the door's lock is held here, so it cannot run them.
		_, err := Complete(s, a.ID, completion{TaskID: a.TaskID, At: time.Now().UnixMilli()}, "hub")
		return err
	})
}

type codeWriter struct {
	http.ResponseWriter
	code int
}

func (c *codeWriter) WriteHeader(n int) { c.code = n; c.ResponseWriter.WriteHeader(n) }

type bodyWriter struct {
	http.ResponseWriter
	code int
	body bytes.Buffer
}

func (c *bodyWriter) WriteHeader(n int) { c.code = n; c.ResponseWriter.WriteHeader(n) }

func (c *bodyWriter) Write(p []byte) (int, error) { c.body.Write(p); return c.ResponseWriter.Write(p) }

// watchTick runs a web tick's end actions once the door has answered "done" for task.complete. The keys are
// {completionId}:{index}, so a repeat id runs nothing.
func watchTick(next http.Handler, s *store.Store, d *actions.Door, w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(b))
	bw := &bodyWriter{ResponseWriter: w, code: http.StatusOK}
	next.ServeHTTP(bw, r)
	var req struct {
		Kind string          `json:"kind"`
		Args json.RawMessage `json:"args"`
	}
	var res struct {
		Status string `json:"status"`
	}
	if bw.code != http.StatusOK || json.Unmarshal(b, &req) != nil || req.Kind != "task.complete" ||
		json.Unmarshal(bw.body.Bytes(), &res) != nil || res.Status != "done" {
		return
	}
	var a struct {
		ID     string `json:"id"`
		TaskID string `json:"taskId"`
	}
	if json.Unmarshal(req.Args, &a) != nil || a.ID == "" || a.TaskID == "" {
		return
	}
	now := time.Now().UnixMilli()
	d.Soon(func() { // a slow lamp never holds up the tick (VF19)
		if err := RunEnd(s, d, a.ID, completion{TaskID: a.TaskID, At: now}); err != nil {
			log.Printf("tasks: end actions for %s: %v", a.ID, err)
		}
	})
}

// Watch wraps the guarded sync handler. After a POST /v1/changes is accepted (status 200), each completion in it
// gets its task's end actions run through the door. After a POST /v1/actions task.complete is done, the same runs
// for that tick (the web view). Each tick is judged by its own time, so a replay does nothing.
func Watch(next http.Handler, s *store.Store, d *actions.Door) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/actions" {
			watchTick(next, s, d, w, r)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/changes" {
			next.ServeHTTP(w, r)
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(b))
		cw := &codeWriter{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(cw, r)
		if cw.code != http.StatusOK {
			return
		}
		var body struct {
			Changes []store.Change `json:"changes"`
		}
		if json.Unmarshal(b, &body) != nil {
			return
		}
		if !slices.ContainsFunc(body.Changes, func(ch store.Change) bool { return ch.Table == completionsTable }) {
			return
		}
		d.Soon(func() {
			for _, ch := range body.Changes {
				var c completion
				if ch.Table != completionsTable || ch.Deleted || json.Unmarshal(ch.Data, &c) != nil || c.TaskID == "" {
					continue
				}
				if err := RunEnd(s, d, ch.ID, c); err != nil {
					log.Printf("tasks: end actions for %s: %v", ch.ID, err)
				}
			}
		})
	})
}
