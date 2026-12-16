// Package importer copies every change from the old battle-center sync add-on into an empty hub, once.
package importer

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
)

// Run reads GET {url}/v1/changes?since=0 from the old add-on and stores every change unchanged, in one
// write, together with a "meta"/"imported" row holding the count. It only reads the old add-on, and does
// nothing when url is empty or the store already holds changes (so it runs once). It returns how many
// changes were copied. On any failure nothing is written and the next start tries again.
func Run(s *store.Store, url, token string) (int, error) {
	if url == "" {
		return 0, nil
	}
	if cs, _, err := s.Since(0); err != nil || len(cs) > 0 {
		return 0, err
	}
	req, err := http.NewRequest("GET", strings.TrimRight(url, "/")+"/v1/changes?since=0", nil)
	if err != nil {
		return 0, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	r, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return 0, fmt.Errorf("old add-on unreachable: %w", err)
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return 0, fmt.Errorf("old add-on answered %d", r.StatusCode)
	}
	var body struct {
		Changes []store.Change `json:"changes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<20)).Decode(&body); err != nil {
		return 0, fmt.Errorf("old add-on sent bad JSON: %w", err)
	}
	meta := store.Change{Table: "meta", ID: "imported", UpdatedAt: time.Now().UnixMilli(), DeviceID: "hub",
		Data: json.RawMessage(fmt.Sprintf(`{"count":%d}`, len(body.Changes)))}
	if _, err := s.Add(append(body.Changes, meta)); err != nil {
		return 0, err
	}
	return len(body.Changes), nil
}
