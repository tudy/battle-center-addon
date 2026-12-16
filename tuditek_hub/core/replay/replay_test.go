package replay

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
)

func lights(id string, attrs map[string]any) bool { return id[:5] == "light" }

func tz() *time.Location { return time.UTC }

// read returns the lines of a day file as generic maps.
func read(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("bad line %q: %v", sc.Text(), err)
		}
		out = append(out, m)
	}
	return out
}

func TestRecorderWritesFilteredLinesAndStartsEachFileWithASnapshot(t *testing.T) {
	dir := t.TempDir()
	r := New(dir, tz, lights)
	s := "on"
	// 2026-12-15 08:00 UTC: a snapshot with one light and one fan (the fan is not recorded).
	r.Line(mirror.Line{Type: "snapshot", T: ms(2026, 12, 15, 8, 0), Local: "08:00", States: []mirror.Entity{
		{EntityID: "light.hall", State: "off"}, {EntityID: "fan.x", State: "on"},
	}})
	r.Line(mirror.Line{Type: "state", T: ms(2026, 12, 15, 8, 1), Local: "08:01", EntityID: "light.hall", State: &s})
	r.Line(mirror.Line{Type: "state", T: ms(2026, 12, 15, 8, 1), Local: "08:01", EntityID: "fan.x", State: &s})
	r.Line(mirror.Line{Type: "tick", T: ms(2026, 12, 15, 8, 2), Local: "08:02"})
	r.Mode("away", time.UnixMilli(ms(2026, 12, 15, 8, 3)))
	r.Mode("away", time.UnixMilli(ms(2026, 12, 15, 8, 4))) // no change, no line

	got := read(t, filepath.Join(dir, "2026-12-15.jsonl"))
	want := []string{"snapshot", "state", "tick", "mode"}
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d: %v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i]["type"] != w {
			t.Errorf("line %d: type %v, want %s", i, got[i]["type"], w)
		}
	}
	if n := len(got[0]["states"].([]any)); n != 1 {
		t.Errorf("snapshot holds %d states, want only the recorded light", n)
	}
}

func TestRecorderNewDayStartsWithSnapshotOfLastStates(t *testing.T) {
	dir := t.TempDir()
	r := New(dir, tz, lights)
	on := "on"
	r.Line(mirror.Line{Type: "snapshot", T: ms(2026, 12, 15, 23, 0), Local: "23:00", States: []mirror.Entity{{EntityID: "light.hall", State: "off"}}})
	r.Line(mirror.Line{Type: "state", T: ms(2026, 12, 15, 23, 30), Local: "23:30", EntityID: "light.hall", State: &on})
	r.Line(mirror.Line{Type: "tick", T: ms(2026, 12, 16, 0, 1), Local: "00:01"})

	got := read(t, filepath.Join(dir, "2026-12-16.jsonl"))
	if len(got) != 2 || got[0]["type"] != "snapshot" {
		t.Fatalf("new day file: %v", got)
	}
	st := got[0]["states"].([]any)[0].(map[string]any)
	if st["state"] != "on" {
		t.Errorf("snapshot of the new day has state %v, want on (the last known)", st["state"])
	}
}

func TestSweepDeletesFilesOlderThan31Days(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"2026-11-13.jsonl", "2026-11-14.jsonl", "2026-12-15.jsonl", "notes.txt"} {
		os.WriteFile(filepath.Join(dir, name), []byte("{}\n"), 0o600)
	}
	r := New(dir, tz, lights)
	n, err := r.Sweep(time.Date(2026, 12, 15, 5, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	// 31 days before 2026-12-15 is 2026-11-14: that day is kept, 11-13 and older go.
	if n != 1 {
		t.Fatalf("removed %d, want 1", n)
	}
	for _, name := range []string{"2026-11-14.jsonl", "2026-12-15.jsonl", "notes.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s should be kept: %v", name, err)
		}
	}
}

func ms(y int, mo time.Month, d, h, m int) int64 {
	return time.Date(y, mo, d, h, m, 0, 0, time.UTC).UnixMilli()
}
