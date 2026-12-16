package boards

import (
	"testing"
	"time"
)

func TestTwoStatusWritesInOneMillisecondBothLand(t *testing.T) {
	defer func(f func() time.Time) { clock = f }(clock)
	clock = func() time.Time { return time.UnixMilli(1700000000000) }
	_, s := newHub(t)
	id := makeBoard(t, s, "stamp", "data", "")
	if err := putStatus(s, id, Status{OK: false, Detail: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := putStatus(s, id, Status{OK: true, LastOkAt: 5}); err != nil {
		t.Fatal(err)
	}
	if st := statusOfBoard(t, s, id); !st.OK || st.Detail != "" {
		t.Fatalf("second write lost, read %+v", st)
	}
	cs, _, err := s.Since(0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range cs {
		if c.Table == "board_status" && c.ID == id {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("board_status writes kept: want 2, got %d", n)
	}
}

func TestStampsStrictlyIncreasePerBoard(t *testing.T) {
	defer func(f func() time.Time) { clock = f }(clock)
	clock = func() time.Time { return time.UnixMilli(1000) }
	stamps.Lock()
	stamps.last = map[string]int64{}
	stamps.Unlock()
	if a, b := stamp("x"), stamp("x"); a != 1000 || b != 1001 {
		t.Fatalf("same millisecond: want 1000 then 1001, got %d then %d", a, b)
	}
	if got := stamp("y"); got != 1000 {
		t.Fatalf("another board starts at now: want 1000, got %d", got)
	}
	clock = func() time.Time { return time.UnixMilli(500) }
	if got := stamp("x"); got != 1002 {
		t.Fatalf("clock went back: want 1002, got %d", got)
	}
}
