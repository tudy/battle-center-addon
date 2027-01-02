package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/people"
)

type ownerKey struct{}

// AsOwner marks a request that sync's guard let in on the sign-in of Home Assistant's owner.
func AsOwner(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), ownerKey{}, true))
}

// asker is who asks about devices: the owner (the setup token or Home Assistant's owner), or a live device and its person.
type asker struct {
	owner          bool
	device, person string // person "" is the house
}

// whoAsks is false for a caller the hub does not know.
func whoAsks(r *http.Request, d *Devices, setup string, dir *people.Directory) (asker, bool) {
	if id, ok := d.Who(Bearer(r)); ok {
		return asker{device: id, person: personOf(dir, id)}, true
	}
	return asker{owner: true}, IsSetup(r, setup) || r.Context().Value(ownerKey{}) != nil
}

// personOf is the person a device is linked to, or "" for the house.
func personOf(dir *people.Directory, device string) string {
	if dir == nil {
		return ""
	}
	p, _ := dir.ByDevice(device)
	return p.ID
}

// manages says whether a may see, remove and bring back device id. The owner: every device. A person's own device: that
// person's devices, and every device while the home has one person. A house device: itself only.
func (a asker) manages(id string, dir *people.Directory) bool {
	return a.owner || id == a.device || a.person != "" && (dir.Sole() || personOf(dir, id) == a.person)
}

// changed is the status for what Revoke or Restore answered.
func changed(err error) (int, error) {
	switch {
	case err == nil:
		return 204, nil
	case errors.Is(err, ErrNotFound):
		return 404, err
	case errors.Is(err, ErrNameTaken):
		return 409, err
	case errors.Is(err, ErrTooLate):
		return 410, err
	}
	return 500, errors.New("could not save the device")
}

// restoreKind is the Undo button of a removal's card.
const restoreKind = "device.restore"

// newFor is how long the card about a new device stays.
const newFor = 24 * time.Hour

// Cards is what the apps show about devices: a removal with Undo while it can be undone, and each device paired in the
// last day, so a pairing nobody asked for is seen. Nothing is stored; the device list says it.
func Cards(d *Devices) cards.Source {
	return func(time.Time) []cards.Card {
		out := []cards.Card{}
		for _, i := range d.List() {
			c := cards.Card{Kind: cards.KindMessage, Lane: cards.LaneNow, Source: "Devices"}
			switch {
			case i.UndoTill > 0:
				removed := i.UndoTill - int64(UndoFor/time.Second)
				args, _ := json.Marshal(map[string]string{"id": i.ID})
				c.ID, c.Title, c.UpdatedAt = "device-removed-"+i.ID+"-"+strconv.FormatInt(removed, 10), i.Name+" was removed", removed*1000
				c.Body = "Its key no longer opens the Hub. You can undo this for 10 minutes."
				c.Actions = []cards.Action{{Label: "Undo", Kind: restoreKind, Args: args}}
			case !i.Revoked && d.now().Unix()-i.Created < int64(newFor/time.Second):
				c.ID, c.Title, c.UpdatedAt = "device-new-"+i.ID, "New device: "+i.Name, i.Created*1000
				c.Body = "It can open the Hub now. Not yours? Remove it on the Hub's Devices page."
			default:
				continue
			}
			out = append(out, c)
		}
		return out
	}
}

// Undo answers the Undo button (POST /v1/actions, kind device.restore) on both ports and passes everything else on. The
// action door knows no person, and a house device must not bring a stolen phone back. It stands behind sync's guard.
func Undo(d *Devices, setup string, dir *people.Directory, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/actions" {
			next.ServeHTTP(w, r)
			return
		}
		b, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(b), r.Body))
		var body struct {
			Kind string
			Args struct{ ID string }
		}
		if json.Unmarshal(b, &body) != nil || body.Kind != restoreKind {
			next.ServeHTTP(w, r)
			return
		}
		c, ok := whoAsks(r, d, setup, dir)
		if !ok || !c.manages(body.Args.ID, dir) {
			http.Error(w, "only your own devices can bring a device back", 403)
			return
		}
		if code, err := changed(d.Restore(body.Args.ID)); err != nil {
			http.Error(w, err.Error(), code)
			return
		}
		writePairJSON(w, 200, map[string]string{"status": "done", "detail": ""})
	})
}
