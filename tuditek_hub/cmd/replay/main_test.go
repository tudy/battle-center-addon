package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tudy/tuditek-hub/modules/home"
)

// The replay case of contract/home/cases.json, written as a day file, gives exactly its expect.
func TestReplayCaseWrittenAsAFile(t *testing.T) {
	raw, err := os.ReadFile("../../contract/home/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Replay []struct {
			Name   string            `json:"name"`
			Lines  []json.RawMessage `json:"lines"`
			Expect any               `json:"expect"`
		} `json:"replay"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Replay) == 0 {
		t.Fatal("no replay case in contract/home/cases.json")
	}
	tc := c.Replay[0]
	var file []byte
	for _, l := range tc.Lines {
		var one bytes.Buffer
		if err := json.Compact(&one, l); err != nil { // one event per line
			t.Fatal(err)
		}
		file = append(append(file, one.Bytes()...), '\n')
	}
	path := filepath.Join(t.TempDir(), "2026-12-15.jsonl")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	recs, _, err := load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := mustJSON(t, home.Replay(recs))
	if !reflect.DeepEqual(got, mustJSON(t, tc.Expect)) {
		t.Fatalf("%s:\n got %v\nwant %v", tc.Name, got, tc.Expect)
	}
}

func TestRenderFormatsPostsAndClears(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d.jsonl")
	os.WriteFile(path, []byte(`{"type":"snapshot","t":0,"local":"08:00","states":[{"entity_id":"sensor.master_bedroom_pm_2_5","state":"5","attributes":{}}]}
{"type":"state","t":60000,"local":"08:01","entityId":"sensor.master_bedroom_pm_2_5","state":"60","attributes":{}}
{"type":"state","t":400000,"local":"08:06","entityId":"sensor.master_bedroom_pm_2_5","state":"5","attributes":{}}
{"type":"tick","t":800000,"local":"08:13"}
`), 0o600)
	got, err := render(path)
	if err != nil {
		t.Fatal(err)
	}
	// Air goes bad at 08:01 (post), is clean from 08:08; the item clears 5 minutes after it went missing (08:13 tick).
	want := []string{"08:01 post home:air", "08:13 clear home:air"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestDiffKeepsOnlyWhatDiffers(t *testing.T) {
	got := diff([]string{"08:01 post home:air", "08:02 clear home:air"}, []string{"08:01 post home:air", "08:03 post home:tv"})
	want := []string{"- 08:02 clear home:air", "+ 08:03 post home:tv"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func mustJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	json.Unmarshal(b, &out)
	return out
}
