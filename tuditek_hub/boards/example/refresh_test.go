package example

import (
	"context"
	"testing"

	"github.com/tudy/tuditek-hub/boards"
)

func TestSampleRefreshReadsItsOwnSample(t *testing.T) {
	out, err := refresh(context.Background(), boards.Input{})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Complete || len(out.Rows) != 2 || out.Rows[0].Key != "alpha" {
		t.Fatalf("sample rows: %+v", out)
	}
	// The example is registered, and a run through the hub's runner gives the same rows.
	got, err := boards.Run(context.Background(), "example", boards.Input{})
	if err != nil || len(got.Rows) != 2 {
		t.Fatalf("run: %v %+v", err, got)
	}
}
