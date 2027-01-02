package inbox

import (
	"encoding/json"

	"github.com/tudy/tuditek-hub/core/cards"
)

// appLabels names the apps for a card. The card never carries a contact name or any text, only the app.
var appLabels = map[string]string{"whatsapp": "WhatsApp", "gmessages": "Google Messages"}

// nowCard is the Now item for an important person's new message. It says the app only, and opens that
// conversation, so the name and the text stay sealed in the inbox until it is opened behind the fingerprint.
func nowCard(app, conversationID string) cards.Card {
	args, _ := json.Marshal(map[string]string{"app": app, "conversationId": conversationID})
	return cards.Card{
		ID: "inbox:" + app + ":" + conversationID, Kind: cards.KindMessage, Lane: cards.LaneNow,
		Title:   "New " + appLabels[app] + " message from someone important",
		Actions: []cards.Action{{Label: "Open", Kind: "inbox.open", Args: args}},
		Alert:   []string{}, // the phone the message came from rang already
	}
}
