package feed

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
)

// RegisterNotify adds the "notify" action to the door: a routine step posts a feed item in the lane it names.
// Refused args post nothing. The card is a message card, the shape every other feed item uses.
func RegisterNotify(reg *actions.Registry, f *Feed) {
	reg.Register("notify", "hub", true, func(args json.RawMessage) error {
		var a struct {
			Text string   `json:"text"`
			Lane string   `json:"lane"`
			To   []string `json:"to"`
		}
		if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Text) == "" ||
			utf8.RuneCountInString(a.Text) > 280 || (a.Lane != cards.LaneNow && a.Lane != cards.LaneToday) {
			return errors.New("notify needs text (1 to 280 characters) and lane now or today")
		}
		if slices.ContainsFunc(a.To, func(to string) bool { return to != "phone" && to != "tablet" && to != "watch" }) {
			return errors.New("notify rings a phone, a tablet or a watch")
		}
		return f.Post(cards.Card{
			ID: fmt.Sprintf("notify:%s:%d", a.Lane, f.stamp()), Kind: cards.KindMessage, Lane: a.Lane, Title: a.Text, Alert: a.To,
		})
	})
}
