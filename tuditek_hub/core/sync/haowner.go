package sync

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	haRemember = 5 * time.Minute // an answer about a token holds this long, so a sync costs Home Assistant nothing
	haBadTries = 10              // tokens Home Assistant may turn down in a minute before the hub stops asking it
)

// deviceKey is the shape auth gives every device key. A Home Assistant token never has it (it has two dots), so a key
// the hub does not know is refused here and Home Assistant never logs a failed sign-in for it.
var deviceKey = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// haOwner says whether a token belongs to Home Assistant's owner. Any other Home Assistant user, a guest or a wall
// panel, is nobody here. haURL holds the addresses to try; the first that answers decides, and "" means nobody is.
func haOwner(haURL string) func(token string) bool {
	type answer struct {
		owner bool
		until time.Time
	}
	var mu sync.Mutex
	known := map[string]answer{}
	tries := []time.Time{} // asked in the last minute and not found to be the owner
	return func(token string) bool {
		if haURL == "" || token == "" || deviceKey.MatchString(token) {
			return false
		}
		t := now()
		mu.Lock()
		for k, a := range known {
			if !t.Before(a.until) {
				delete(known, k)
			}
		}
		if a, hit := known[token]; hit {
			mu.Unlock()
			return a.owner
		}
		recent := tries[:0]
		for _, at := range tries {
			if t.Sub(at) < time.Minute {
				recent = append(recent, at)
			}
		}
		tries = recent
		if len(tries) >= haBadTries {
			mu.Unlock()
			return false
		}
		tries = append(tries, t) // counted before the answer, so many at once cannot slip past
		mu.Unlock()

		owner, answered := false, false
		for _, u := range strings.Fields(haURL) {
			if owner, answered = askHA(u, token); answered {
				break
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if answered {
			known[token] = answer{owner, t.Add(haRemember)}
		}
		if (owner || !answered) && len(tries) > 0 { // no bad try: take its place back
			tries = tries[:len(tries)-1]
		}
		return owner
	}
}

// askHA asks the Home Assistant at base whose token this is. Only its websocket says so. answered is false when it gave
// no clear yes or no, so the next address is tried and nothing is remembered.
func askHA(base, token string) (owner, answered bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, strings.TrimRight(base, "/")+"/api/websocket", nil)
	if err != nil {
		return false, false
	}
	defer conn.CloseNow()
	var m struct {
		Type    string `json:"type"`
		Success bool   `json:"success"`
		Result  struct {
			IsOwner bool `json:"is_owner"`
		} `json:"result"`
	}
	if wsjson.Read(ctx, conn, &m) != nil || m.Type != "auth_required" {
		return false, false
	}
	if wsjson.Write(ctx, conn, map[string]string{"type": "auth", "access_token": token}) != nil || wsjson.Read(ctx, conn, &m) != nil {
		return false, false
	}
	if m.Type != "auth_ok" {
		return false, m.Type == "auth_invalid"
	}
	if wsjson.Write(ctx, conn, map[string]any{"id": 1, "type": "auth/current_user"}) != nil || wsjson.Read(ctx, conn, &m) != nil {
		return false, false
	}
	return m.Success && m.Result.IsOwner, m.Type == "result" && m.Success
}
