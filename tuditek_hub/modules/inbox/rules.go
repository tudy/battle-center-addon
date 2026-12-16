package inbox

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// The nine rules of contract/inbox/README.md. Each has the same name in every copy of the contract. No clock and
// no store here: the caller passes the time in.

const (
	dayMs      = 86400000
	replyMs    = 600000 // rule 8: a reply not handed to the phone within 10 minutes expires
	maxTextLen = 4000   // rule 3, in code points, ellipsis included
)

// packages maps the two relayed messaging apps to their names (rule 1).
var packages = map[string]string{
	"com.whatsapp":                      "whatsapp",
	"com.google.android.apps.messaging": "gmessages",
}

// known lists the apps the hub stores. The route checks it before it reads a conversation.
var known = map[string]bool{"whatsapp": true, "gmessages": true}

// AppOf is rule 1: the app a package is relayed as, or "" when it is not relayed.
func AppOf(pkg string, enabled []string) string {
	app, ok := packages[pkg]
	if !ok {
		return ""
	}
	for _, e := range enabled {
		if e == app {
			return app
		}
	}
	return ""
}

// Notification is the part of a phone notification that rules 2 and 3 read.
type Notification struct {
	Text         string
	Category     string
	GroupSummary bool
	Ongoing      bool
}

// Relayable is rule 2: not a group summary, not an ongoing notice, not a call, and something left after cleaning.
func Relayable(n Notification) bool {
	return !n.GroupSummary && !n.Ongoing && n.Category != "call" && Clean(n.Text) != ""
}

// invisible is what rule 3 removes: control characters except newline and tab, and the direction marks.
var invisible = regexp.MustCompile(`[\x{0}-\x{8}\x{B}-\x{1F}\x{7F}\x{200E}\x{200F}\x{202A}-\x{202E}\x{2066}-\x{2069}]`)
var blankLines = regexp.MustCompile(`\n{3,}`)

// Clean is rule 3. HTML is kept as text: the screens escape it.
func Clean(t string) string {
	t = blankLines.ReplaceAllString(invisible.ReplaceAllString(t, ""), "\n\n")
	t = strings.TrimSpace(t)
	if utf8.RuneCountInString(t) > maxTextLen {
		t = string([]rune(t)[:maxTextLen-1]) + "…"
	}
	return t
}

var codeWord = regexp.MustCompile(`(?i)\b(code|verification|verify|otp|passcode|pin|one[- ]time)\b`)
var secretDigits = regexp.MustCompile(`\b\d{3}[- ]\d{3}\b|\b\d{4,8}\b`)

// Redact is rule 4: when a code word is present, every run of 4 to 8 digits and every 123-456 becomes ••••.
func Redact(t string) (string, bool) {
	if !codeWord.MatchString(t) {
		return t, false
	}
	out := secretDigits.ReplaceAllString(t, "••••")
	return out, out != t
}

// Expired is rule 5: older than days.
func Expired(postedAt, now int64, days int) bool {
	return now-postedAt > int64(days)*dayMs
}

// MessageID is rule 6: the same message posted again keeps its id, so the hub stores it once.
func MessageID(app, conversationID string, postedAt int64) string {
	return fmt.Sprintf("%s:%s:%d", app, conversationID, postedAt)
}

// Lane is rule 7: "now" for an important person's message to the owner, otherwise "" (inbox only).
func Lane(fromSelf, important bool) string {
	if important && !fromSelf {
		return "now"
	}
	return ""
}

// ReplyExpired is rule 8.
func ReplyExpired(createdAt, now int64) bool {
	return now-createdAt > replyMs
}

// Turn is one message as rule 9 sees it.
type Turn struct {
	PostedAt int64
	FromSelf bool
	CanReply bool
}

// ReplyAllowed is rule 9: the newest message from them has a reply box and is at most a day old.
func ReplyAllowed(turns []Turn, now int64) bool {
	var theirs *Turn
	for i := range turns {
		t := &turns[i]
		if !t.FromSelf && (theirs == nil || t.PostedAt > theirs.PostedAt) {
			theirs = t
		}
	}
	return theirs != nil && theirs.CanReply && now-theirs.PostedAt <= dayMs
}
