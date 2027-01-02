package sweep

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSweepRecordsTimeNameAndSize(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 16, 5, 0, 0, 0, time.UTC)
	name := "sync-2026-12-16.sealed"
	os.WriteFile(filepath.Join(dir, name), []byte("12345"), 0o600)
	if err := record(dir, Last{At: now}, nil); err != nil {
		t.Fatal(err)
	}
	l := ReadLast(dir, now.Add(time.Hour))
	if l.Missing || !l.OK || l.File != name || l.Size != 5 || !l.At.Equal(now) || l.Restore != "ok" {
		t.Fatalf("last = %+v", l)
	}
}

func TestOldRecordReadsAsMissing(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 16, 5, 0, 0, 0, time.UTC)
	record(dir, Last{At: now}, nil)
	if !ReadLast(dir, now.Add(27*time.Hour)).Missing {
		t.Fatal("a 27-hour-old record should read as missing")
	}
}

func TestFreshInstallIsNotMissingUntil26HoursAfterStart(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 16, 5, 0, 0, 0, time.UTC)
	if ReadLast(dir, now.Add(100*time.Hour)).Missing {
		t.Fatal("no start marker and no record should not read as missing")
	}
	if err := MarkStart(dir, now); err != nil {
		t.Fatal(err)
	}
	if err := MarkStart(dir, now.Add(time.Hour)); err != nil { // second start keeps the first
		t.Fatal(err)
	}
	if ReadLast(dir, now.Add(25*time.Hour)).Missing {
		t.Fatal("25 hours after the first start should not be missing yet")
	}
	if !ReadLast(dir, now.Add(27*time.Hour)).Missing {
		t.Fatal("27 hours after the first start with no sweep should be missing")
	}
}

func TestHealthRouteReturnsLastSweep(t *testing.T) {
	dir := t.TempDir()
	record(dir, Last{At: time.Now()}, nil)
	mux := http.NewServeMux()
	Routes(mux, dir)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/v1/health", nil))
	var got map[string]Last
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || !got["sweep"].OK || got["sweep"].Missing {
		t.Fatalf("health = %s (%v)", w.Body, err)
	}
}
