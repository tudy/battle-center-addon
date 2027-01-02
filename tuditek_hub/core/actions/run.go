package actions

import "encoding/json"

// Run decides and records one action exactly as POST /v1/actions does, for a module's own actions (a task's end
// actions, a mode's actions), and waits for the answer. It returns the status (done, duplicate, stale, would have run,
// unknown or refused) and its detail.
func (d *Door) Run(key, kind string, args json.RawMessage, issuedAt int64, device string) (status, detail string, err error) {
	res, err := d.Do(request{Key: key, Kind: kind, Args: args, IssuedAt: issuedAt, Device: device})
	return res.Status, res.Detail, err
}

// Send is Run for a tap someone waits on: see send.
func (d *Door) Send(key, kind string, args json.RawMessage, issuedAt int64, device string) (status, detail string, err error) {
	res, err := d.send(request{Key: key, Kind: kind, Args: args, IssuedAt: issuedAt, Device: device})
	return res.Status, res.Detail, err
}

// Submit is Run without the detail.
func (d *Door) Submit(key, kind string, args json.RawMessage, issuedAt int64, device string) (string, error) {
	status, _, err := d.Run(key, kind, args, issuedAt, device)
	return status, err
}
