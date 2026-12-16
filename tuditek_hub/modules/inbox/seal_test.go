package inbox

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/crypt"
)

// Inbox text is sealed in the store (IN5): no word of a message or a name reaches the data file in plain text.
func TestRowHoldsNoWordOfMessage(t *testing.T) {
	r := newRig(t)
	if w := r.post("Meet me at the blue gate", t0-60000); w.Code != 200 {
		t.Fatalf("post: %d %s", w.Code, w.Body)
	}
	r.do("POST", "/v1/inbox/replies", `{"app":"whatsapp","conversationId":"c7f3","text":"Yes at the gate","key":"k5"}`)
	raw := string(mustAll(t, r.s))
	for _, word := range []string{"blue gate", "Mum", "Yes at the gate"} {
		if strings.Contains(raw, word) {
			t.Errorf("the store holds %q in plain text", word)
		}
	}
	var got struct {
		Messages []Message `json:"messages"`
		Replies  []Reply   `json:"replies"`
	}
	json.Unmarshal(r.do("GET", "/v1/inbox/whatsapp/c7f3", "").Body.Bytes(), &got)
	if len(got.Messages) != 1 || got.Messages[0].Text != "Meet me at the blue gate" || got.Messages[0].ConversationName != "Mum" {
		t.Fatalf("GET does not return the message whole: %+v", got.Messages)
	}
	if len(got.Replies) != 1 || got.Replies[0].Text != "Yes at the gate" {
		t.Fatalf("GET does not return the reply whole: %+v", got.Replies)
	}
}

// With no key the inbox refuses to store anything, so a message is never kept unencrypted (IN0).
func TestNoKeyRefusesPostAndReply(t *testing.T) {
	r := newRigWith(t, nil)
	if w := r.post("hello", t0-60000); w.Code != 503 || !strings.Contains(w.Body.String(), "the inbox needs KEY_PATH") {
		t.Fatalf("post without key: %d %s", w.Code, w.Body)
	}
	if w := r.do("POST", "/v1/inbox/replies", `{"app":"whatsapp","conversationId":"c7f3","text":"hi","key":"k1"}`); w.Code != 503 {
		t.Fatalf("reply without key: %d %s", w.Code, w.Body)
	}
	if msgs, _ := live[Message](r.s, tblMessages); len(msgs) != 0 {
		t.Fatalf("a message was stored without a key: %d", len(msgs))
	}
}

// Rows stored plain before IN5 stay readable as they are, and are sealed on their next write.
func TestLegacyPlainRowsReadAndSealOnWrite(t *testing.T) {
	r := newRig(t)
	old := Message{ID: "whatsapp:c7f3:old", App: "whatsapp", ConversationID: "c7f3", ConversationName: "Mum",
		Text: "old plain text", PostedAt: t0 - 60000, Owner: "tudy", Device: "phone-1", Untrusted: true}
	if err := put(r.s, tblMessages, old.ID, t0-60000, "phone-1", old); err != nil {
		t.Fatal(err)
	}
	rep := Reply{ID: "r-legacy", App: "whatsapp", ConversationID: "c7f3", Text: "legacy reply", Status: "queued",
		CreatedAt: t0, Device: "phone-1", Owner: "tudy"}
	if err := put(r.s, tblReplies, rep.ID, t0, "phone-1", rep); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Messages []Message `json:"messages"`
	}
	json.Unmarshal(r.do("GET", "/v1/inbox/whatsapp/c7f3", "").Body.Bytes(), &got)
	if len(got.Messages) != 1 || got.Messages[0].Text != "old plain text" {
		t.Fatalf("legacy row not readable: %+v", got.Messages)
	}
	w := r.do("POST", "/v1/inbox/replies/r-legacy", `{"status":"sent","at":1}`)
	if w.Code != 200 {
		t.Fatalf("sent: %d %s", w.Code, w.Body)
	}
	var sent Reply
	json.Unmarshal(w.Body.Bytes(), &sent)
	if sent.Text != "legacy reply" || sent.Status != "sent" {
		t.Fatalf("reply after write: %+v", sent)
	}
	// The newest write is sealed. The old plain change stays in the store's history (shortcut: no history rewrite).
	reps, _ := live[Reply](r.s, tblReplies)
	if len(reps) != 1 || !strings.HasPrefix(reps[0].V.Text, sealedPrefix) {
		t.Fatalf("the newest write is not sealed: %+v", reps)
	}
}

// A sealed field opens only with the key that sealed it.
func TestSealedTextNeedsItsKey(t *testing.T) {
	k1, _ := crypt.NewKey()
	k2, _ := crypt.NewKey()
	s, err := sealText(k1, "private")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := openText(k1, s); err != nil || got != "private" {
		t.Fatalf("open with own key: %q %v", got, err)
	}
	if _, err := openText(k2, s); err == nil {
		t.Fatal("open with another key succeeded")
	}
	if _, err := sealText(nil, "x"); err == nil {
		t.Fatal("seal with no key succeeded")
	}
}
