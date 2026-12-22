package inbox

import (
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/search"
	"github.com/tudy/tuditek-hub/core/store"
)

// SearchSource is the messages in the one search box (contract/search). Names and texts are sealed in the store (IN5),
// so they are opened here, into search's memory-only index and nowhere else. A message that does not open with key is
// left out, so one damaged row never stops the whole search.
func SearchSource(key []byte) search.Source {
	return search.Source{Group: "inbox", Tables: []string{tblMessages}, Load: func(s *store.Store, _ *feed.Feed) ([]search.Doc, error) {
		rs, err := live[Message](s, tblMessages)
		if err != nil {
			return nil, err
		}
		out := make([]search.Doc, 0, len(rs))
		for _, r := range rs {
			m, err := mapMessage(r.V, func(t string) (string, error) { return openText(key, t) })
			if err != nil {
				continue
			}
			d := search.Doc{ID: r.ID, Group: "inbox", Table: tblMessages, Title: m.ConversationName, Subtitle: short(m.Text, 120),
				Open: "/inbox/" + m.App + "/" + m.ConversationID, UpdatedAt: r.At, Owner: m.Owner, Shared: m.Shared,
				Untrusted: true, Fields: map[string]string{"text": m.Text}}
			if m.Sender != nil {
				d.Fields["sender"] = *m.Sender
			}
			out = append(out, d)
		}
		return out, nil
	}}
}
