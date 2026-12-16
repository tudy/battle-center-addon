package sweep

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestPruneKeepsTheNewest14(t *testing.T) {
	dir := t.TempDir()
	for d := 1; d <= 20; d++ {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("sync-2026-12-%02d.sealed", d)), []byte("x"), 0o600)
	}
	if err := Prune(dir, keepBackups); err != nil {
		t.Fatal(err)
	}
	for d := 1; d <= 20; d++ {
		_, err := os.Stat(filepath.Join(dir, fmt.Sprintf("sync-2026-12-%02d.sealed", d)))
		if (d <= 6) == (err == nil) {
			t.Fatalf("day %d: kept=%v, want kept=%v", d, err == nil, d > 6)
		}
	}
}

func TestPruneNeverDeletesOtherNames(t *testing.T) {
	dir := t.TempDir()
	others := []string{"last.json", "started", "sync-2026-12-01.sealed.bak", "notes.sealed", "sync-x.sealed"}
	for _, n := range others {
		os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600)
	}
	for d := 1; d <= 3; d++ {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("sync-2026-11-%02d.sealed", d)), []byte("x"), 0o600)
	}
	if err := Prune(dir, 1); err != nil {
		t.Fatal(err)
	}
	for _, n := range others {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Fatalf("%s was deleted: %v", n, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "sync-2026-11-03.sealed")); err != nil {
		t.Fatal("the newest sweep backup should stay")
	}
}
