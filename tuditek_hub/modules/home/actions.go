// Package home: the actions this module accepts. Each is safe (a phone, tablet or the web view may tap it) or desk-only.
package home

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tudy/tuditek-hub/core/actions"
)

// Caller is the Home Assistant call path (core/ha Client); a test passes a fake. Nil means no Home Assistant link.
type Caller interface {
	CallService(domain, service string, entityIDs []string, data json.RawMessage) error
}

// Register adds the open action: a card button that opens a screen in the app. It runs on the device, so the hub
// has nothing to do; it is safe, so a phone or tablet may tap it. It also adds the three device-sheet extras
// (BCX12h), all safe and run on the hub through ha: the Dyson's oscillation, the vacuum's fan speed and the TV's input.
func Register(reg *actions.Registry, ha Caller) {
	reg.Register("open", "device", true, func(json.RawMessage) error { return nil })
	call := func(domain, service string, ids []string, data map[string]any) error {
		if ha == nil {
			return fmt.Errorf("home assistant is not connected")
		}
		b, _ := json.Marshal(data)
		return ha.CallService(domain, service, ids, b)
	}
	reg.Register("home.oscillate", "hub", true, func(raw json.RawMessage) error {
		var a struct {
			On *bool `json:"on"`
		}
		if err := json.Unmarshal(raw, &a); err != nil || a.On == nil {
			return fmt.Errorf("on (true or false) is required")
		}
		return call("fan", "oscillate", []string{dyFan}, map[string]any{"oscillating": *a.On})
	})
	reg.Register("home.vacuum.fanSpeed", "hub", true, func(raw json.RawMessage) error {
		var a struct {
			EntityID string `json:"entityId"`
			Speed    string `json:"speed"`
		}
		if err := json.Unmarshal(raw, &a); err != nil || a.Speed == "" || !strings.HasPrefix(a.EntityID, "vacuum.") {
			return fmt.Errorf("a vacuum entityId and a speed are required")
		}
		return call("vacuum", "set_fan_speed", []string{a.EntityID}, map[string]any{"fan_speed": a.Speed})
	})
	reg.Register("home.tv.source", "hub", true, func(raw json.RawMessage) error {
		var a struct {
			Source string `json:"source"`
		}
		if err := json.Unmarshal(raw, &a); err != nil || a.Source == "" {
			return fmt.Errorf("source is required")
		}
		return call("media_player", "select_source", []string{tvID}, map[string]any{"source": a.Source})
	})
}
