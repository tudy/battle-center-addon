// Package example is the sample refresh script. It reads its own sample and never the network.
package example

import (
	"context"
	_ "embed"
	"encoding/json"
	"time"

	"github.com/tudy/tuditek-hub/boards"
)

//go:embed testdata/sample.json
var sample []byte

func init() {
	boards.Register(boards.Script{Slug: "example", Every: time.Hour, Hosts: []string{}, Refresh: refresh})
}

// refresh returns the sample rows. Hosts is empty: it makes no request.
func refresh(_ context.Context, _ boards.Input) (boards.Output, error) {
	var out boards.Output
	err := json.Unmarshal(sample, &out)
	return out, err
}
