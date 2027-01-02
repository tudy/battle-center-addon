package sync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/tudy/tuditek-hub/core/store"
)

// Checks a module registers on tables it owns. POST /v1/changes runs them on each batch a device sends and answers
// 422 naming the rule, storing nothing of that batch. The hub's own writes (store.Add) skip them.
var (
	checkMu sync.Mutex
	checks  = map[string]func(json.RawMessage) error{}
	befores []func(*store.Store, []store.Change) ([]store.Change, error)
)

// BadRequest marks a check's error as a 400 instead of the default 422 (a contract that names 400 uses it).
func BadRequest(err error) error { return badRequest{err} }

type badRequest struct{ error }

func (b badRequest) Unwrap() error { return b.error }

// refused marks what a check said about a batch.
type refused struct{ error }

func (r refused) Unwrap() error { return r.error }

// statusOf is the answer to a batch that settle turned down.
func statusOf(err error) int {
	switch {
	case errors.As(err, new(badRequest)):
		return 400
	case errors.Is(err, errNotYours), errors.As(err, new(refused)):
		return 422 // not 403: see mayWrite
	}
	return 500
}

// Check registers fn as the field rules of table: it sees the data of every change (deletes excepted) of that table.
func Check(table string, fn func(data json.RawMessage) error) {
	checkMu.Lock()
	defer checkMu.Unlock()
	checks[table] = fn
}

// Shape makes the rule of table that a row is a JSON object T can read, so what the hub later reads is readable.
// A field T has no name for, a missing one and a null all pass (contract/tasks rule 2).
func Shape[T any](table string) {
	Check(table, func(data json.RawMessage) error {
		var v T
		if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) || json.Unmarshal(data, &v) != nil {
			return errors.New("not a row of this table") // the JSON error may hold a value
		}
		return nil
	})
}

// Before registers a batch rule: it may refuse the batch or rewrite it (add or change changes) before the checks run.
// It is for rules one change cannot see alone, such as cells that depend on columns in the same batch.
func Before(fn func(s *store.Store, batch []store.Change) ([]store.Change, error)) {
	checkMu.Lock()
	defer checkMu.Unlock()
	befores = append(befores, fn)
}

// runChecks is the batch after every Before rule, or the first rule it breaks.
func runChecks(s *store.Store, batch []store.Change) ([]store.Change, error) {
	checkMu.Lock()
	bs := append([]func(*store.Store, []store.Change) ([]store.Change, error){}, befores...)
	checkMu.Unlock()
	var err error
	for _, b := range bs {
		if batch, err = b(s, batch); err != nil {
			return nil, err
		}
	}
	for _, c := range batch {
		checkMu.Lock()
		fn := checks[c.Table]
		checkMu.Unlock()
		if fn == nil || c.Deleted {
			continue
		}
		if err := fn(c.Data); err != nil {
			return nil, fmt.Errorf("%s %s: %w", c.Table, c.ID, err)
		}
	}
	return batch, nil
}
