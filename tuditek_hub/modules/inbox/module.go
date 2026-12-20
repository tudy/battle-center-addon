// Package inbox holds the messages relayed from the phone (WhatsApp, Google Messages), the quick replies sent back,
// and which conversations matter. Every row is private to its owner (shared: false). Message text is written by
// other people, so it is stored marked untrusted, and no rule, action or routine reads it.
package inbox

import (
	"encoding/json"
	"fmt"
	"log"

	"github.com/tudy/tuditek-hub/core/store"
)

const (
	tblMessages = "inbox_messages"
	tblReplies  = "inbox_replies"
	tblPeople   = "inbox_people"
	tblReads    = "inbox_reads"
	hubDevice   = "hub"
)

// SearchFields lists what search can find in this module. Text from outside is untrusted.
var SearchFields = []string{"conversationName", "sender", "text"}

// Message is one relayed notification (contract: inbox_messages). Text is after rules 3 and 4.
type Message struct {
	ID               string  `json:"id"`
	App              string  `json:"app"`
	ConversationID   string  `json:"conversationId"`
	ConversationName string  `json:"conversationName"`
	Sender           *string `json:"sender"`
	Text             string  `json:"text"`
	Redacted         bool    `json:"redacted"`
	FromSelf         bool    `json:"fromSelf"`
	Group            bool    `json:"group"`
	CanReply         bool    `json:"canReply"`
	PostedAt         int64   `json:"postedAt"`
	ReceivedAt       int64   `json:"receivedAt"`
	Device           string  `json:"device"`
	Owner            string  `json:"owner"`
	Shared           bool    `json:"shared"`
	Untrusted        bool    `json:"untrusted"`
}

// Reply is a quick reply (contract: inbox_replies). Text is the owner's own, so it is trusted.
type Reply struct {
	ID             string `json:"id"`
	App            string `json:"app"`
	ConversationID string `json:"conversationId"`
	Text           string `json:"text"`
	Status         string `json:"status"` // queued | sent | failed | expired
	Detail         string `json:"detail"`
	CreatedAt      int64  `json:"createdAt"`
	SentAt         *int64 `json:"sentAt"`
	Device         string `json:"device"`
	Owner          string `json:"owner"`
	Shared         bool   `json:"shared"`
}

// Person marks a conversation as important (contract: inbox_people). Its id is app:conversationId.
type Person struct {
	ID             string `json:"id"`
	App            string `json:"app"`
	ConversationID string `json:"conversationId"`
	Important      bool   `json:"important"`
	Owner          string `json:"owner"`
	Shared         bool   `json:"shared"`
}

// ReadMark is how far a person has read one conversation: messages posted after UpTo are unread (0: all unread).
// Its id is owner|app|conversationId.
type ReadMark struct {
	ID             string `json:"id"`
	App            string `json:"app"`
	ConversationID string `json:"conversationId"`
	UpTo           int64  `json:"upTo"`
	Owner          string `json:"owner"`
	Shared         bool   `json:"shared"`
}

// rec is the newest change of one id: its value, its id and the time it was written (the store's UpdatedAt).
type rec[T any] struct {
	ID string
	At int64
	V  T
}

// live returns the live rows of a table, newest change of each id, deleted ones left out, in seq order.
func live[T any](s *store.Store, tbl string) ([]rec[T], error) {
	cs, err := s.Latest(tbl)
	if err != nil {
		return nil, err
	}
	out := []rec[T]{}
	for _, c := range cs {
		if c.Deleted {
			continue
		}
		var v T
		if err := json.Unmarshal(c.Data, &v); err != nil {
			return nil, fmt.Errorf("%s %s: %w", tbl, c.ID, err)
		}
		out = append(out, rec[T]{ID: c.ID, At: c.UpdatedAt, V: v})
	}
	return out, nil
}

// find returns the live row with this id.
func find[T any](s *store.Store, tbl, id string) (rec[T], bool, error) {
	rs, err := live[T](s, tbl)
	if err != nil {
		return rec[T]{}, false, err
	}
	for _, r := range rs {
		if r.ID == id {
			return r, true, nil
		}
	}
	return rec[T]{}, false, nil
}

// stamp returns now, moved one millisecond past prev, so the store keeps a write in the same millisecond.
func stamp(now, prev int64) int64 {
	if now <= prev {
		return prev + 1
	}
	return now
}

func put(s *store.Store, tbl, id string, at int64, device string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.Add([]store.Change{{Table: tbl, ID: id, UpdatedAt: at, DeviceID: device, Data: b}})
	return err
}

// Sweep is the daily job: it deletes messages posted more than keepDays ago, and replies created that long ago,
// with a deleted change for each. It logs ids only and returns how many rows it removed.
func Sweep(s *store.Store, now int64, keepDays int) (int, error) {
	var cs []store.Change
	msgs, err := live[Message](s, tblMessages)
	if err != nil {
		return 0, err
	}
	for _, r := range msgs {
		if Expired(r.V.PostedAt, now, keepDays) {
			cs = append(cs, store.Change{Table: tblMessages, ID: r.ID, UpdatedAt: stamp(now, r.At), DeviceID: hubDevice, Deleted: true})
		}
	}
	reps, err := live[Reply](s, tblReplies)
	if err != nil {
		return 0, err
	}
	for _, r := range reps {
		if Expired(r.V.CreatedAt, now, keepDays) {
			cs = append(cs, store.Change{Table: tblReplies, ID: r.ID, UpdatedAt: stamp(now, r.At), DeviceID: hubDevice, Deleted: true})
		}
	}
	if len(cs) == 0 {
		return 0, nil
	}
	if _, err := s.Add(cs); err != nil {
		return 0, err
	}
	log.Printf("inbox: sweep removed %d rows", len(cs))
	return len(cs), nil
}
