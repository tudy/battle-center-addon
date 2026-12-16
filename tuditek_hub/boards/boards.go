// Package boards is the registry of refresh scripts (contract/boards, "Refresh scripts"). Each script is one
// folder boards/{slug}/ in this repository, reviewed code, registered from its own init().
package boards

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Limit is how long one run may take (contract: 60 seconds).
const Limit = 60 * time.Second

// Column is a board column as a script sees it: its name is the key of Cells.
type Column struct {
	ID   string
	Name string
	Type string
}

// Row is a board row as a script sees it: Cells map a column name to its value.
type Row struct {
	Key   string
	Cells map[string]any
}

// Board is the board a run is for.
type Board struct {
	ID   string
	Name string
	Slug string
}

// Input is what a run gets: the board, its columns and its rows now.
type Input struct {
	Board   Board
	Columns []Column
	Rows    []Row
	Now     time.Time
}

// OutputRow is one row a script produced, keyed by the script's own key.
type OutputRow struct {
	Key   string         `json:"key"`
	Cells map[string]any `json:"cells"`
}

// Output is what a script returns. Complete means Rows is the whole table: rows not listed are removed.
type Output struct {
	Complete bool        `json:"complete"`
	Rows     []OutputRow `json:"rows"`
}

// Script is one registered refresh script. Every is the default interval; Hosts are the only hosts it may reach.
type Script struct {
	Slug    string
	Every   time.Duration
	Hosts   []string
	Refresh func(ctx context.Context, in Input) (Output, error)
}

var (
	mu      sync.RWMutex
	scripts = map[string]Script{}
)

// Register adds a script. A bad or repeated script is a build mistake, so it panics at start-up.
func Register(s Script) {
	if s.Slug == "" || s.Refresh == nil {
		panic("boards: a script needs a slug and a Refresh")
	}
	mu.Lock()
	defer mu.Unlock()
	if _, dup := scripts[s.Slug]; dup {
		panic(fmt.Sprintf("boards: script %q registered twice", s.Slug))
	}
	scripts[s.Slug] = s
}

// Lookup returns the registered script for slug.
func Lookup(slug string) (Script, bool) {
	mu.RLock()
	defer mu.RUnlock()
	s, ok := scripts[slug]
	return s, ok
}

type clientKey struct{}

// Client is the HTTP client a script must use. It refuses every host the script did not list, and anything not https.
// Without a run it refuses everything.
func Client(ctx context.Context) *http.Client {
	if c, ok := ctx.Value(clientKey{}).(*http.Client); ok {
		return c
	}
	return &http.Client{Transport: refuse{}}
}

// refuse is the transport outside a run: no request leaves.
type refuse struct{}

func (refuse) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no network outside a refresh run")
}

type allowed struct {
	hosts map[string]bool
	next  http.RoundTripper
}

func (a allowed) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" {
		return nil, fmt.Errorf("host %s refused: only https is allowed", r.URL.Host)
	}
	if !a.hosts[r.URL.Hostname()] {
		return nil, fmt.Errorf("host %s is not allowed for this script", r.URL.Hostname())
	}
	return a.next.RoundTrip(r)
}

// Run runs the script for slug on in, within Limit. A refused host, an error or a timeout is an error.
func Run(ctx context.Context, slug string, in Input) (Output, error) {
	s, ok := Lookup(slug)
	if !ok {
		return Output{}, fmt.Errorf("no refresh script named %q", slug)
	}
	hosts := map[string]bool{}
	for _, h := range s.Hosts {
		hosts[h] = true
	}
	client := &http.Client{Transport: allowed{hosts: hosts, next: http.DefaultTransport}, Timeout: Limit}
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, clientKey{}, client), Limit)
	defer cancel()
	type result struct {
		out Output
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := s.Refresh(ctx, in)
		done <- result{out, err}
	}()
	select {
	case r := <-done:
		return r.out, r.err
	case <-ctx.Done():
		return Output{}, fmt.Errorf("timed out after %d seconds", int(Limit/time.Second))
	}
}
