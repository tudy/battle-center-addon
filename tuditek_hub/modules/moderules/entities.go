package moderules

import (
	"encoding/json"
	"log"
	"slices"
	"strings"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/ha"
)

const missingCard = "moderules:missing"

// named lists every Home Assistant id the modes act on, sorted, each once.
func named() []string {
	out := []string{}
	for _, e := range modes {
		for _, a := range e.Actions {
			type ids struct {
				EntityID []string `json:"entityId"`
			}
			var args struct {
				ids
				Steps []ids `json:"steps"`
			}
			if json.Unmarshal(a.Args, &args) != nil {
				continue
			}
			out = append(out, args.EntityID...)
			for _, s := range args.Steps {
				out = append(out, s.EntityID...)
			}
		}
	}
	out = slices.DeleteFunc(out, func(id string) bool { return strings.Contains(id, "*") }) // a pattern names whatever is there
	slices.Sort(out)
	return slices.Compact(out)
}

// missing is the named ids Home Assistant does not have. A domain it lists nothing of yet is still loading, not missing.
func missing(have []string) []string {
	ids, domains := map[string]bool{}, map[string]bool{}
	for _, id := range have {
		d, _, _ := strings.Cut(id, ".")
		ids[id], domains[d] = true, true
	}
	out := []string{}
	for _, id := range named() {
		if d, _, _ := strings.Cut(id, "."); domains[d] && !ids[id] {
			out = append(out, id)
		}
	}
	return out
}

// CheckEntities says "needs you" when a mode names something Home Assistant no longer has: it answers "ok" to a
// call for a missing scene, so nothing else would tell.
func CheckEntities(h interface{ Entities() ([]ha.Entity, error) }, f *feed.Feed) {
	list, err := h.Entities()
	if err != nil {
		log.Printf("moderules: check the modes' entities: %v", err)
		return
	}
	have := make([]string, len(list))
	for i, e := range list {
		have[i] = e.EntityID
	}
	gone := missing(have)
	if len(gone) == 0 {
		err = f.Clear(missingCard)
	} else {
		err = f.Post(cards.Card{ID: missingCard, Kind: cards.KindMessage, Lane: cards.LaneNow, Title: "A mode needs you",
			Body: "Home Assistant has no " + strings.Join(gone, ", ") + ", so that part of the mode does nothing."})
	}
	if err != nil {
		log.Printf("moderules: %s: %v", missingCard, err)
	}
}
