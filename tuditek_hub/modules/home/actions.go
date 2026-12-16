// Package home: the actions this module accepts. Each is safe (a phone, tablet or the web view may tap it) or desk-only.
package home

import (
	"encoding/json"

	"github.com/tudy/tuditek-hub/core/actions"
)

// Register adds the open action: a card button that opens a screen in the app. It runs on the device, so the hub
// has nothing to do; it is safe, so a phone or tablet may tap it.
func Register(reg *actions.Registry) {
	reg.Register("open", "device", true, func(json.RawMessage) error { return nil })
}
