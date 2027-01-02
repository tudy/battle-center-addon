package sync

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type haServer struct {
	*httptest.Server
	asked atomic.Int32
}

// fakeHA is a Home Assistant with an owner (token ha-owner) and a guest (ha-guest). It never leaves this computer.
func fakeHA(t *testing.T) *haServer {
	t.Helper()
	h := &haServer{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.asked.Add(1)
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.URL.Path == "/api/" && (tok == "ha-owner" || tok == "ha-guest") { // Home Assistant says yes to both here
			return
		}
		if r.URL.Path != "/api/websocket" {
			http.Error(w, "no", 401)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		var m map[string]any
		wsjson.Write(r.Context(), c, map[string]any{"type": "auth_required"})
		if wsjson.Read(r.Context(), c, &m) != nil {
			return
		}
		token := m["access_token"]
		if token != "ha-owner" && token != "ha-guest" {
			wsjson.Write(r.Context(), c, map[string]any{"type": "auth_invalid"})
			return
		}
		wsjson.Write(r.Context(), c, map[string]any{"type": "auth_ok"})
		if wsjson.Read(r.Context(), c, &m) != nil || m["type"] != "auth/current_user" {
			return
		}
		wsjson.Write(r.Context(), c, map[string]any{"id": m["id"], "type": "result", "success": true, "result": map[string]any{"is_owner": token == "ha-owner"}})
	}))
	t.Cleanup(h.Close)
	return h
}

// clock stops the hub's clock at t and returns how to move it.
func clock(t *testing.T, at time.Time) func(time.Duration) {
	t.Helper()
	old := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = old })
	return func(d time.Duration) { at = at.Add(d) }
}

// 020: a removed phone keeps knocking with its old key. Home Assistant must not hear of it, or it bans the hub.
func TestDeviceShapedKeysNeverReachHomeAssistant(t *testing.T) {
	ha := fakeHA(t)
	h := httptest.NewServer(Routes(http.NewServeMux(), newStore(t), "", ha.URL, nil, nil))
	t.Cleanup(h.Close)
	for i := 0; i < 20; i++ {
		if c := getStatus(t, h.URL, fmt.Sprintf("%043d", i)); c != 401 {
			t.Fatal(c)
		}
	}
	if n := ha.asked.Load(); n != 0 {
		t.Fatalf("Home Assistant was asked about %d device keys", n)
	}
}

func TestBadTokensAreRememberedAndSlowed(t *testing.T) {
	move := clock(t, time.Unix(1_800_000_000, 0))
	ha := fakeHA(t)
	isOwner := haOwner(ha.URL)
	for i := 0; i < 20; i++ {
		if isOwner("same.wrong.token") {
			t.Fatal("a wrong token is the owner")
		}
	}
	if n := ha.asked.Load(); n != 1 {
		t.Fatalf("one wrong token asked %d times", n)
	}
	var all gosync.WaitGroup
	for i := 0; i < 50; i++ { // at once, as a guesser would
		all.Add(1)
		go func() { defer all.Done(); isOwner(fmt.Sprintf("wrong.token.%d", i)) }()
	}
	all.Wait()
	if n := ha.asked.Load(); n != haBadTries {
		t.Fatalf("Home Assistant was asked %d times in a minute, want %d", n, haBadTries)
	}
	move(time.Minute)
	if !isOwner("ha-owner") {
		t.Fatal("the owner is still shut out a minute later")
	}
}

// The owner who is already signed in does not notice somebody else's guessing.
func TestOwnerStaysInWhileBadTokensAreSlowed(t *testing.T) {
	clock(t, time.Unix(1_800_000_000, 0))
	isOwner := haOwner(fakeHA(t).URL)
	if !isOwner("ha-owner") {
		t.Fatal("the owner is refused")
	}
	for i := 0; i < 30; i++ {
		isOwner(fmt.Sprintf("wrong.token.%d", i))
	}
	if !isOwner("ha-owner") {
		t.Fatal("somebody's guessing shut the owner out")
	}
}

func TestUnreachableHomeAssistantIsNotRemembered(t *testing.T) {
	var up atomic.Bool
	ha := fakeHA(t)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			http.Error(w, "starting", 502)
			return
		}
		ha.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	isOwner := haOwner(front.URL)
	for i := 0; i < 15; i++ {
		if isOwner("ha-owner") {
			t.Fatal("let in without an answer")
		}
	}
	up.Store(true)
	if !isOwner("ha-owner") {
		t.Fatal("the owner is shut out after Home Assistant came back")
	}
}
