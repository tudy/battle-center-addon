// Package hatest is a Home Assistant for tests, on 127.0.0.1 only: its websocket makes and removes long-lived keys, as
// homeassistant/components/auth does. Nothing but tests imports it.
package hatest

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// SignIn is the owner's own sign-in.
const SignIn = "aa.owner.sign-in"

// Keys is the websocket of that Home Assistant.
type Keys struct {
	URL   string // set by Serve
	mu    sync.Mutex
	names map[string]string // number -> client_name of each key that lives
	n     int
	down  bool
}

// KeyOf is the key with that number.
func KeyOf(number string) string {
	return "h." + base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"`+number+`"}`)) + ".s"
}

// Serve starts one that ends with the test.
func Serve(t testing.TB) *Keys {
	h := &Keys{}
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	h.URL = s.URL
	return h
}

// SetDown makes it stop answering, or answer again.
func (h *Keys) SetDown(down bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.down = down
}

func (h *Keys) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	down := h.down
	h.mu.Unlock()
	if down {
		http.Error(w, "starting", 503)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := r.Context()
	var in map[string]any
	_ = wsjson.Write(ctx, c, map[string]any{"type": "auth_required"})
	if wsjson.Read(ctx, c, &in) != nil {
		return
	}
	token, _ := in["access_token"].(string)
	h.mu.Lock()
	number := ""
	for n := range h.names {
		if KeyOf(n) == token {
			number = n
		}
	}
	h.mu.Unlock()
	if token != SignIn && number == "" {
		_ = wsjson.Write(ctx, c, map[string]any{"type": "auth_invalid"})
		return
	}
	_ = wsjson.Write(ctx, c, map[string]any{"type": "auth_ok"})
	if wsjson.Read(ctx, c, &in) != nil {
		return
	}
	out := map[string]any{"id": in["id"], "type": "result", "success": true}
	h.mu.Lock()
	switch in["type"] {
	case "auth/current_user":
		out["result"] = map[string]any{"is_owner": true}
	case "auth/long_lived_access_token":
		name := in["client_name"].(string)
		for _, x := range h.names {
			if x == name {
				out["success"], out["error"] = false, map[string]any{"code": "unknown_error"}
			}
		}
		h.n++
		id := fmt.Sprintf("number-%d", h.n)
		if h.names == nil {
			h.names = map[string]string{}
		}
		h.names[id] = name
		out["result"] = KeyOf(id)
	case "auth/delete_refresh_token":
		id := in["refresh_token_id"].(string)
		if h.names[id] == "" {
			out["success"], out["error"] = false, map[string]any{"code": "invalid_token_id"}
		}
		delete(h.names, id)
		if id == number { // the key that asked is gone, and its connection with it
			h.mu.Unlock()
			return
		}
	}
	h.mu.Unlock()
	_ = wsjson.Write(ctx, c, out)
}

// Lives are the names of the keys that live, without what makes them unique.
func (h *Keys) Lives() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []string{}
	for _, n := range h.names {
		out = append(out, strings.Split(n, " ·")[0])
	}
	return out
}
