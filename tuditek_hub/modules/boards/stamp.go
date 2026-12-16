package boards

import (
	"sync"
	"time"
)

// clock is the time source for status stamps; tests replace it.
var clock = time.Now

// stamps keeps the last stamp given to each board's status, so no two status writes of one board share a time.
var stamps = struct {
	sync.Mutex
	last map[string]int64
}{last: map[string]int64{}}

// stamp returns the time for a board's next status write: now, or one millisecond past the board's last
// stamp when two writes land in the same millisecond. The store keys a change on its time, so a repeat
// would be dropped without a word.
func stamp(boardID string) int64 {
	stamps.Lock()
	defer stamps.Unlock()
	t := clock().UnixMilli()
	if last, ok := stamps.last[boardID]; ok && t <= last {
		t = last + 1
	}
	stamps.last[boardID] = t
	return t
}
