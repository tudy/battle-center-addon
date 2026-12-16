package inbox

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"github.com/tudy/tuditek-hub/core/crypt"
)

// sealedPrefix marks a field sealed with the hub key. A row stored before IN5 has no prefix and is read as it is.
const sealedPrefix = "sealed:"

// errNoKey is the refusal when no sealing key is loaded: the inbox never stores its text plain.
var errNoKey = errors.New("the inbox needs KEY_PATH")

// sealText returns s sealed with key, as base64 behind sealedPrefix.
func sealText(key []byte, s string) (string, error) {
	if len(key) == 0 {
		return "", errNoKey
	}
	blob, err := crypt.Seal(key, []byte(s))
	if err != nil {
		return "", err
	}
	return sealedPrefix + base64.StdEncoding.EncodeToString(blob), nil
}

// openText returns the plain text of a stored field. A field without the prefix is returned as it is.
// shortcut: a legacy plain text that starts with "sealed:" is read as sealed and fails; IN5 never stores that.
func openText(key []byte, s string) (string, error) {
	if !strings.HasPrefix(s, sealedPrefix) {
		return s, nil
	}
	if len(key) == 0 {
		return "", errNoKey
	}
	blob, err := base64.StdEncoding.DecodeString(s[len(sealedPrefix):])
	if err != nil {
		return "", err
	}
	plain, err := crypt.Open(key, blob)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// mapMessage applies f to each personal text field of m: the conversation name, the text and the sender.
func mapMessage(m Message, f func(string) (string, error)) (Message, error) {
	var err error
	if m.ConversationName, err = f(m.ConversationName); err != nil {
		return m, err
	}
	if m.Text, err = f(m.Text); err != nil {
		return m, err
	}
	if m.Sender != nil {
		s, err := f(*m.Sender)
		if err != nil {
			return m, err
		}
		m.Sender = &s
	}
	return m, nil
}

// mapReply applies f to the reply text.
func mapReply(r Reply, f func(string) (string, error)) (Reply, error) {
	var err error
	r.Text, err = f(r.Text)
	return r, err
}

// seal and open use the api's key for mapMessage and mapReply.
func (a *api) seal(s string) (string, error) { return sealText(a.key, s) }
func (a *api) open(s string) (string, error) { return openText(a.key, s) }

// needKey answers 503 and reports false when no key is loaded.
func (a *api) needKey(w http.ResponseWriter) bool {
	if len(a.key) == 0 {
		http.Error(w, errNoKey.Error(), http.StatusServiceUnavailable)
		return false
	}
	return true
}

// writeMessage stores m with its text sealed. Caller has checked the key.
func (a *api) writeMessage(id string, at int64, device string, m Message) error {
	sealed, err := mapMessage(m, a.seal)
	if err != nil {
		return err
	}
	return put(a.s, tblMessages, id, at, device, sealed)
}

// writeReply stores r with its text sealed. Caller has checked the key.
func (a *api) writeReply(id string, at int64, device string, r Reply) error {
	sealed, err := mapReply(r, a.seal)
	if err != nil {
		return err
	}
	return put(a.s, tblReplies, id, at, device, sealed)
}
