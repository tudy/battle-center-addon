// Package keys makes and removes long-lived keys of Home Assistant over its websocket.
package keys

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// ErrSignIn is Home Assistant not taking a token: it was removed there, or has run out.
var ErrSignIn = errors.New("home assistant does not take this sign-in")

// lasts is how long a made key lasts, as the one Home Assistant's own profile page makes.
const lasts = 3650

// ask signs in with token at the first of bases that answers, sends msg and returns the result, and where it was. Errors never
// hold a token. code is Home Assistant's own word for a refusal.
func ask(ctx context.Context, bases []string, token string, msg map[string]any) (result json.RawMessage, base, code string, err error) {
	err = errors.New("no address of home assistant")
	for _, base = range bases {
		if result, code, err = askOne(ctx, base, token, msg); err == nil || code != "" || errors.Is(err, ErrSignIn) {
			return result, base, code, err
		}
	}
	return nil, "", "", err
}

func askOne(ctx context.Context, base, token string, msg map[string]any) (json.RawMessage, string, error) {
	conn, _, err := websocket.Dial(ctx, strings.TrimRight(base, "/")+"/api/websocket", nil)
	if err != nil {
		return nil, "", err
	}
	defer conn.CloseNow()
	var m struct {
		Type    string          `json:"type"`
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
		Error   struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := wsjson.Read(ctx, conn, &m); err != nil {
		return nil, "", err
	}
	if m.Type != "auth_required" {
		return nil, "", errors.New("this is not home assistant")
	}
	if err := wsjson.Write(ctx, conn, map[string]string{"type": "auth", "access_token": token}); err != nil {
		return nil, "", err
	}
	if err := wsjson.Read(ctx, conn, &m); err != nil {
		return nil, "", err
	}
	if m.Type != "auth_ok" {
		return nil, "", ErrSignIn
	}
	msg["id"] = 1
	if err := wsjson.Write(ctx, conn, msg); err != nil {
		return nil, "", err
	}
	if err := wsjson.Read(ctx, conn, &m); err != nil {
		return nil, "", err
	}
	if m.Type != "result" || !m.Success {
		return nil, m.Error.Code, fmt.Errorf("home assistant refused %v (%s)", msg["type"], m.Error.Code)
	}
	return m.Result, "", nil
}

// Make makes a long-lived key named name for the person who signs in with token. number is what Home Assistant knows it by
// (the iss of the key), and base the address that answered.
func Make(ctx context.Context, bases []string, token, name string) (key, number, base string, err error) {
	raw, base, _, err := ask(ctx, bases, token, map[string]any{"type": "auth/long_lived_access_token", "lifespan": lasts, "client_name": name})
	if err != nil {
		return "", "", "", err
	}
	var claims struct {
		Iss string `json:"iss"`
	}
	if json.Unmarshal(raw, &key) == nil {
		if parts := strings.Split(key, "."); len(parts) == 3 {
			if b, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
				_ = json.Unmarshal(b, &claims)
			}
		}
	}
	if claims.Iss == "" {
		return "", "", "", errors.New("home assistant made a key that can't be read")
	}
	return key, claims.Iss, base, nil
}

// Drop removes the key with that number, which belongs to the person who signs in with token. One that is gone is fine.
func Drop(ctx context.Context, bases []string, token, number string) error {
	_, _, code, err := ask(ctx, bases, token, map[string]any{"type": "auth/delete_refresh_token", "refresh_token_id": number})
	if code == "invalid_token_id" {
		return nil
	}
	return err
}
