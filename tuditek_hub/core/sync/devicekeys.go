package sync

import (
	"crypto/subtle"
	"strings"

	"github.com/tudy/tuditek-hub/core/auth"
)

// devicesAllow accepts a Bearer device key that is live, or the old shared token while it is still switched on.
// A nil devices list means no device keys yet, so only the shared token counts.
func devicesAllow(d *auth.Devices, token, header string) bool {
	key, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || key == "" {
		return false
	}
	if d != nil && d.Check(key) {
		return true
	}
	shared := d == nil || d.SharedTokenOn()
	return shared && token != "" && subtle.ConstantTimeCompare([]byte(header), []byte("Bearer "+token)) == 1
}
