package workouts

import (
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
)

func setChange(id string, at int64, device string, reps int, deleted bool) store.Change {
	return store.Change{Table: "sets", ID: id, UpdatedAt: at, DeviceID: device, Deleted: deleted, Data: fmt.Appendf(nil, `{"id":%q,"workoutId":"w","exerciseId":"e","number":1,"reps":%d}`, id, reps)}
}

// The kept sets are always what a fresh read gives: new, changed, older, deleted and put-back rows, and another store.
func TestLoggedIsWhatTheStoreHolds(t *testing.T) {
	x, other := start(t), start(t)
	var l setLog
	for i, c := range []store.Change{
		setChange("a", 5, "phone", 1, false), setChange("b", 5, "phone", 2, false), setChange("a", 6, "phone", 3, false),
		setChange("b", 4, "phone", 9, false), setChange("b", 5, "watch", 7, false), setChange("b", 5, "a", 8, false),
		setChange("a", 7, "phone", 3, true), setChange("a", 8, "phone", 4, false),
		{Table: "tasks", ID: "a", UpdatedAt: 99, DeviceID: "phone", Data: []byte(`{}`)},
	} {
		if _, err := x.s.Add([]store.Change{c}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			got, err := l.all(x.s)
			want, _ := load(x.s, "sets", func(string, *Set) bool { return false })
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("after %d: %v, want %v (%v)", i, got, want, err)
			}
		}
	}
	if got, err := l.all(other.s); err != nil || len(got) != 0 {
		t.Fatalf("another store: %v %v", got, err)
	}
}

// Audit routinez-049: with two years of training, the sets are not all read again each time the TV or the phone asks.
func TestLoggedReadsOnlyNewRows(t *testing.T) {
	x := start(t)
	cs := []store.Change{}
	for i := range 7200 {
		cs = append(cs, setChange(fmt.Sprint("s", i), 1, "phone", 5, false))
	}
	if _, err := x.s.Add(cs); err != nil {
		t.Fatal(err)
	}
	took := func(f func() ([]Set, error)) time.Duration {
		best := time.Duration(math.MaxInt64)
		for range 5 {
			at := time.Now()
			if got, err := f(); err != nil || len(got) < 7200 {
				t.Fatal(len(got), err)
			}
			best = min(best, time.Since(at))
		}
		return best
	}
	var l setLog
	l.all(x.s)
	kept := took(func() ([]Set, error) { return l.all(x.s) })
	read := took(func() ([]Set, error) { return load(x.s, "sets", func(string, *Set) bool { return false }) })
	t.Logf("kept %v, read %v", kept, read)
	if kept*10 > read {
		t.Errorf("kept %v, want under a tenth of a whole read, %v", kept, read)
	}
}
