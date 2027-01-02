package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func task(id string, at int64, dev, title string) Change {
	return Change{Table: "tasks", ID: id, UpdatedAt: at, DeviceID: dev, Data: json.RawMessage(`{"title":"` + title + `"}`)}
}

func titles(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		var d struct{ Title string }
		json.Unmarshal(r, &d)
		out = append(out, d.Title)
	}
	return out
}

func TestChangesSinceReturnsOnlyNewer(t *testing.T) {
	s := newStore(t)
	s.Add([]Change{task("a", 1, "p", "A"), task("b", 2, "p", "B")})
	seq, _ := s.Add([]Change{task("c", 3, "p", "C")})
	got, max, err := s.Since(2)
	if err != nil || len(got) != 1 || got[0].ID != "c" || max != seq {
		t.Fatalf("got %v max %d seq %d err %v", got, max, seq, err)
	}
}

func TestNewerUpdateWinsInTasksView(t *testing.T) {
	s := newStore(t)
	s.Add([]Change{task("a", 10, "p", "new")})
	s.Add([]Change{task("a", 5, "t", "old")})
	if g := titles(t, s); len(g) != 1 || g[0] != "new" {
		t.Fatal(g)
	}
}

func TestTieBreaksOnDeviceId(t *testing.T) {
	s := newStore(t)
	s.Add([]Change{task("a", 10, "z", "phone")})
	s.Add([]Change{task("a", 10, "a", "tab")})
	if g := titles(t, s); len(g) != 1 || g[0] != "phone" {
		t.Fatal(g)
	}
}

func TestDeletedTaskLeavesView(t *testing.T) {
	s := newStore(t)
	s.Add([]Change{task("a", 1, "p", "A")})
	d := task("a", 2, "p", "A")
	d.Deleted = true
	s.Add([]Change{d})
	if g := titles(t, s); len(g) != 0 {
		t.Fatal(g)
	}
}

func TestCompletionsFromBothDevicesKept(t *testing.T) {
	s := newStore(t)
	mk := func(dev string) Change {
		return Change{Table: "completions", ID: "c-" + dev, UpdatedAt: 7, DeviceID: dev, Data: json.RawMessage(`{}`)}
	}
	s.Add([]Change{mk("phone")})
	s.Add([]Change{mk("tab")})
	s.Add([]Change{mk("tab")}) // a retried upload must not duplicate
	got, _, _ := s.Since(0)
	if len(got) != 2 {
		t.Fatalf("want 2 completions, got %d", len(got))
	}
}

func TestIdleMemoryUnder20MB(t *testing.T) {
	s := newStore(t)
	var cs []Change
	for i := 0; i < 10000; i++ {
		cs = append(cs, task("t"+strconv.Itoa(i), int64(i), "p", "x"))
	}
	if _, err := s.Add(cs); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	if m.HeapAlloc > 20<<20 {
		t.Fatalf("heap %d MB", m.HeapAlloc>>20)
	}
}

// UXA2d: the id tells a device the change log it holds a seq of is gone (the shadow hub lives in memory).
func TestIDKeptOnDiskNewInMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sync.db")
	a, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	id := a.ID()
	a.Close()
	b, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	m1, _ := OpenStore(":memory:")
	defer m1.Close()
	m2, _ := OpenStore(":memory:")
	defer m2.Close()
	if id == "" || b.ID() != id || m1.ID() == m2.ID() || m1.ID() == "" {
		t.Fatal(id, b.ID(), m1.ID(), m2.ID())
	}
}

// VF14: the Preview copy is on disk while the hub runs, and nobody finds it there, then or later.
func TestANamelessStoreLeavesNoFile(t *testing.T) {
	here, tmp := t.TempDir(), t.TempDir()
	t.Chdir(here)
	t.Setenv("TMPDIR", tmp)
	t.Setenv("SQLITE_TMPDIR", tmp)
	a, err := OpenStore(Nameless)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := OpenStore(Nameless)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	big := json.RawMessage(`"` + strings.Repeat("x", 8<<20) + `"`) // more than SQLite keeps in memory
	if _, err := a.Add([]Change{{Table: "tasks", ID: "a", UpdatedAt: 1, DeviceID: "d", Data: big}}); err != nil {
		t.Fatal(err)
	}
	if rows, err := a.Latest("tasks"); err != nil || len(rows) != 1 || len(rows[0].Data) != len(big) {
		t.Errorf("%d rows, %v", len(rows), err)
	}
	if rows, err := b.Latest("tasks"); err != nil || len(rows) != 0 {
		t.Errorf("another nameless store sees %d rows, %v", len(rows), err)
	}
	for _, dir := range []string{here, tmp} {
		if left, _ := os.ReadDir(dir); len(left) != 0 && runtime.GOOS != "windows" { // Windows shows it until it is closed
			t.Errorf("a file can be found: %v", left)
		}
	}
}
