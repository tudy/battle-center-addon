package auth

import "time"

// SetNow moves the device list's clock in tests.
func (d *Devices) SetNow(now func() time.Time) { d.now = now }
