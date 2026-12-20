package inbox

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

// Caller is who asked, worked out by the hub (wired in HB18): a person's device key, or the household token.
type Caller struct {
	Person string // the person behind a personal device key; "" for the household token
	Device string
	House  bool // a House screen (wall tablet, TV): refused every inbox call
}

// Who returns the caller of a request.
type Who func(r *http.Request) Caller

// Settings are the inbox settings. Apps defaults to both messaging apps, KeepDays to 365. Now is the clock (nil is the
// wall clock; tests set it).
type Settings struct {
	Apps     []string
	KeepDays int
	Now      func() int64
}

const (
	maxBody        = 64 << 10 // request bodies above this are refused with 413
	postsPerHour   = 600      // POST /v1/inbox a device an hour
	repliesPerHour = 20       // replies a conversation an hour
	hourMs         = 3600000
	pageSize       = 50
	maxReplyRunes  = 1000
)

// api holds what the routes share. mu serialises writes, so a check and its write cannot interleave.
type api struct {
	s   *store.Store
	f   *feed.Feed
	who Who
	set Settings

	key []byte // the sealing key (IN5); nil means no KEY_PATH: posts and replies are refused

	mu    sync.Mutex
	posts map[string][]int64 // device -> post times within the last hour (shortcut: lost on restart)
}

// Routes serves the inbox endpoints. The mux must be guarded by the device-key check, so no request is anonymous.
// key seals the message and reply text in the store (IN5); with no key the writes answer 503.
func Routes(mux *http.ServeMux, s *store.Store, f *feed.Feed, who Who, set Settings, key []byte) {
	if set.Now == nil {
		set.Now = func() int64 { return time.Now().UnixMilli() }
	}
	if set.KeepDays == 0 {
		set.KeepDays = 365
	}
	if len(set.Apps) == 0 {
		set.Apps = []string{"whatsapp", "gmessages"}
	}
	a := &api{s: s, f: f, who: who, set: set, key: key, posts: map[string][]int64{}}
	mux.HandleFunc("POST /v1/inbox", a.post)
	mux.HandleFunc("GET /v1/inbox", a.list)
	mux.HandleFunc("GET /v1/inbox/replies", a.queued)
	mux.HandleFunc("GET /v1/inbox/{app}/{conversationId}", a.conversation)
	mux.HandleFunc("POST /v1/inbox/{app}/{conversationId}/read", a.markRead)
	mux.HandleFunc("POST /v1/inbox/replies", a.reply)
	mux.HandleFunc("POST /v1/inbox/replies/{id}", a.replyResult)
	mux.HandleFunc("PUT /v1/inbox/people/{app}/{conversationId}", a.person)
}

// personal returns the caller when it is a person's own device. Otherwise it writes 403 and returns false.
func (a *api) personal(w http.ResponseWriter, r *http.Request) (Caller, bool) {
	c := a.who(r)
	if c.House || c.Person == "" {
		http.Error(w, "the inbox belongs to a person's own device", http.StatusForbidden)
		return c, false
	}
	return c, true
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(v)
	var big *http.MaxBytesError
	switch {
	case err == nil:
		return true
	case errors.As(err, &big):
		http.Error(w, "request is too large", http.StatusRequestEntityTooLarge)
	default:
		http.Error(w, "bad JSON: "+err.Error(), http.StatusBadRequest)
	}
	return false
}

func send(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func ckey(owner, app, conversationID string) string {
	return owner + "|" + app + "|" + conversationID
}

// replyID makes the same key always name the same reply, so a retried send queues nothing new.
func replyID(owner, key string) string {
	h := sha256.Sum256([]byte(owner + "\x00" + key))
	return "r-" + hex.EncodeToString(h[:16])
}

// short cuts s to n code points, ellipsis included.
func short(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// allowPost counts a device's posts in the last hour and reports whether one more is allowed.
func (a *api) allowPost(device string, now int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	kept := a.posts[device][:0]
	for _, t := range a.posts[device] {
		if now-t < hourMs {
			kept = append(kept, t)
		}
	}
	if len(kept) >= postsPerHour {
		a.posts[device] = kept
		return false
	}
	a.posts[device] = append(kept, now)
	return true
}

// importantOf reads the person's mark on a conversation. Caller holds a.mu.
func (a *api) importantOf(owner, app, conversationID string) (bool, error) {
	p, ok, err := find[Person](a.s, tblPeople, app+":"+conversationID)
	return ok && p.V.Owner == owner && p.V.Important, err
}

// POST /v1/inbox: the phone sends one notification. Rules 1 to 6 decide stored, duplicate, skipped or refused.
func (a *api) post(w http.ResponseWriter, r *http.Request) {
	c, ok := a.personal(w, r)
	if !ok || !a.needKey(w) {
		return
	}
	var in struct {
		PackageName      string  `json:"packageName"`
		ConversationID   string  `json:"conversationId"`
		ConversationName string  `json:"conversationName"`
		Sender           *string `json:"sender"`
		Text             string  `json:"text"`
		PostedAt         int64   `json:"postedAt"`
		FromSelf         bool    `json:"fromSelf"`
		Group            bool    `json:"group"`
		CanReply         bool    `json:"canReply"`
		GroupSummary     bool    `json:"groupSummary"`
		Ongoing          bool    `json:"ongoing"`
		Category         string  `json:"category"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.ConversationID == "" || len(in.ConversationID) > 200 || in.PostedAt <= 0 {
		http.Error(w, "needs conversationId (1 to 200 characters) and postedAt", http.StatusBadRequest)
		return
	}
	now := a.set.Now()
	if !a.allowPost(c.Device, now) {
		http.Error(w, "too many messages from this device; try again within the hour", http.StatusTooManyRequests)
		return
	}
	app := AppOf(in.PackageName, a.set.Apps)
	if app == "" || !Relayable(Notification{Text: in.Text, Category: in.Category, GroupSummary: in.GroupSummary, Ongoing: in.Ongoing}) {
		status := "skipped"
		if app == "" {
			status = "refused"
		}
		send(w, http.StatusOK, map[string]string{"status": status, "id": ""})
		return
	}
	if Expired(in.PostedAt, now, a.set.KeepDays) {
		send(w, http.StatusOK, map[string]string{"status": "skipped", "id": ""})
		return
	}
	id := MessageID(app, in.ConversationID, in.PostedAt)
	text, redacted := Redact(Clean(in.Text))
	a.mu.Lock()
	defer a.mu.Unlock()
	seen, err := a.s.Seen(tblMessages, id, 0)
	if err != nil {
		fail(w, err)
		return
	}
	if seen {
		send(w, http.StatusOK, map[string]string{"status": "duplicate", "id": id})
		return
	}
	device := c.Device
	if device == "" {
		device = "phone"
	}
	var sender *string
	if in.Sender != nil {
		s := short(Clean(*in.Sender), 200)
		sender = &s
	}
	m := Message{
		ID: id, App: app, ConversationID: in.ConversationID,
		ConversationName: short(Clean(in.ConversationName), 200), Sender: sender,
		Text: text, Redacted: redacted, FromSelf: in.FromSelf, Group: in.Group, CanReply: in.CanReply,
		PostedAt: in.PostedAt, ReceivedAt: now, Device: device, Owner: c.Person, Shared: false, Untrusted: true,
	}
	if err := a.writeMessage(id, now, device, m); err != nil {
		fail(w, err)
		return
	}
	log.Printf("inbox: stored %s", id) // ids only, never text
	important, err := a.importantOf(c.Person, app, in.ConversationID)
	if err != nil {
		fail(w, err)
		return
	}
	if Lane(in.FromSelf, important) == "now" {
		if err := a.f.Post(nowCard(app, in.ConversationID)); err != nil {
			log.Printf("inbox: now card %s: %v", id, err)
		}
	}
	send(w, http.StatusOK, map[string]string{"status": "stored", "id": id})
}

// GET /v1/inbox: one row per conversation, newest first. canReply is rule 9 at the time of the request.
func (a *api) list(w http.ResponseWriter, r *http.Request) {
	c, ok := a.personal(w, r)
	if !ok {
		return
	}
	now := a.set.Now()
	msgs, err := live[Message](a.s, tblMessages)
	if err != nil {
		fail(w, err)
		return
	}
	people, err := live[Person](a.s, tblPeople)
	if err != nil {
		fail(w, err)
		return
	}
	important := map[string]bool{}
	for _, p := range people {
		if p.V.Owner == c.Person {
			important[ckey(c.Person, p.V.App, p.V.ConversationID)] = p.V.Important
		}
	}
	marks, err := live[ReadMark](a.s, tblReads)
	if err != nil {
		fail(w, err)
		return
	}
	read := map[string]int64{}
	for _, m := range marks {
		if m.V.Owner == c.Person {
			read[ckey(c.Person, m.V.App, m.V.ConversationID)] = m.V.UpTo
		}
	}
	type conv struct {
		last   Message
		turns  []Turn
		unread int
	}
	convs := map[string]*conv{}
	for _, rr := range msgs {
		m := rr.V
		if m.Owner != c.Person {
			continue
		}
		k := ckey(c.Person, m.App, m.ConversationID)
		cv := convs[k]
		if cv == nil {
			cv = &conv{}
			convs[k] = cv
		}
		cv.turns = append(cv.turns, Turn{PostedAt: m.PostedAt, FromSelf: m.FromSelf, CanReply: m.CanReply})
		if m.PostedAt >= cv.last.PostedAt {
			cv.last = m
		}
		if !m.FromSelf && m.PostedAt > read[k] {
			cv.unread++
		}
	}
	type row struct {
		App              string `json:"app"`
		ConversationID   string `json:"conversationId"`
		ConversationName string `json:"conversationName"`
		LastText         string `json:"lastText"`
		LastAt           int64  `json:"lastAt"`
		Unread           int    `json:"unread"`
		Important        bool   `json:"important"`
		CanReply         bool   `json:"canReply"`
	}
	out := []row{}
	for k, cv := range convs {
		last, err := mapMessage(cv.last, a.open)
		if err != nil {
			fail(w, err)
			return
		}
		out = append(out, row{
			App: last.App, ConversationID: last.ConversationID, ConversationName: last.ConversationName,
			LastText: last.Text, LastAt: last.PostedAt, Unread: cv.unread,
			Important: important[k], CanReply: ReplyAllowed(cv.turns, now),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastAt > out[j].LastAt })
	send(w, http.StatusOK, out)
}

// GET /v1/inbox/{app}/{conversationId}?before=: 50 messages at a time, oldest first, with the replies. The first
// page marks the conversation read.
func (a *api) conversation(w http.ResponseWriter, r *http.Request) {
	c, ok := a.personal(w, r)
	if !ok {
		return
	}
	app, convID := r.PathValue("app"), r.PathValue("conversationId")
	if !known[app] {
		http.NotFound(w, r)
		return
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	msgs, err := live[Message](a.s, tblMessages)
	if err != nil {
		fail(w, err)
		return
	}
	page := []Message{}
	var newest int64
	for _, rr := range msgs {
		m := rr.V
		if m.Owner != c.Person || m.App != app || m.ConversationID != convID {
			continue
		}
		newest = max(newest, m.PostedAt)
		if before == 0 || m.PostedAt < before {
			page = append(page, m)
		}
	}
	sort.Slice(page, func(i, j int) bool { return page[i].PostedAt < page[j].PostedAt })
	if len(page) > pageSize {
		page = page[len(page)-pageSize:]
	}
	for i := range page {
		if page[i], err = mapMessage(page[i], a.open); err != nil {
			fail(w, err)
			return
		}
	}
	reps, err := live[Reply](a.s, tblReplies)
	if err != nil {
		fail(w, err)
		return
	}
	replies := []Reply{}
	for _, rr := range reps {
		if rr.V.Owner == c.Person && rr.V.App == app && rr.V.ConversationID == convID {
			rv, err := mapReply(rr.V, a.open)
			if err != nil {
				fail(w, err)
				return
			}
			replies = append(replies, rv)
		}
	}
	sort.Slice(replies, func(i, j int) bool { return replies[i].CreatedAt < replies[j].CreatedAt })
	if before == 0 && newest > 0 {
		if err := a.setRead(c, app, convID, newest); err != nil {
			fail(w, err)
			return
		}
	}
	send(w, http.StatusOK, map[string]any{"messages": page, "replies": replies})
}

// setRead stores how far the caller has read a conversation.
func (a *api) setRead(c Caller, app, convID string, upTo int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := ckey(c.Person, app, convID)
	prev, found, err := find[ReadMark](a.s, tblReads, id)
	if err != nil {
		return err
	}
	at := a.set.Now()
	if found {
		if upTo != 0 && prev.V.UpTo > upTo { // a slower request never moves the mark back
			upTo = prev.V.UpTo
		}
		if prev.V.UpTo == upTo {
			return nil
		}
		at = stamp(at, prev.At)
	}
	return put(a.s, tblReads, id, at, c.Device, ReadMark{ID: id, App: app, ConversationID: convID, UpTo: upTo, Owner: c.Person})
}

// POST /v1/inbox/{app}/{conversationId}/read: mark the caller's conversation read up to its newest message, or
// unread with {"unread": true}.
func (a *api) markRead(w http.ResponseWriter, r *http.Request) {
	c, ok := a.personal(w, r)
	if !ok {
		return
	}
	app, convID := r.PathValue("app"), r.PathValue("conversationId")
	var in struct {
		Unread bool `json:"unread"`
	}
	if r.ContentLength != 0 && !decode(w, r, &in) {
		return
	}
	if !known[app] {
		http.NotFound(w, r)
		return
	}
	msgs, err := live[Message](a.s, tblMessages)
	if err != nil {
		fail(w, err)
		return
	}
	var newest int64
	foreign := false
	for _, rr := range msgs {
		if m := rr.V; m.App == app && m.ConversationID == convID {
			if m.Owner == c.Person {
				newest = max(newest, m.PostedAt)
			} else {
				foreign = true
			}
		}
	}
	if newest == 0 {
		if foreign {
			http.Error(w, "not your conversation", http.StatusForbidden)
		} else {
			http.NotFound(w, r)
		}
		return
	}
	if in.Unread {
		newest = 0
	}
	if err := a.setRead(c, app, convID, newest); err != nil {
		fail(w, err)
		return
	}
	send(w, http.StatusOK, map[string]any{"app": app, "conversationId": convID, "read": !in.Unread})
}

// POST /v1/inbox/replies: queue a reply. Same key twice returns the first reply and queues nothing.
func (a *api) reply(w http.ResponseWriter, r *http.Request) {
	c, ok := a.personal(w, r)
	if !ok || !a.needKey(w) {
		return
	}
	var in struct {
		App            string `json:"app"`
		ConversationID string `json:"conversationId"`
		Text           string `json:"text"`
		Key            string `json:"key"`
	}
	if !decode(w, r, &in) {
		return
	}
	text := strings.TrimSpace(in.Text)
	if n := utf8.RuneCountInString(text); n < 1 || n > maxReplyRunes {
		http.Error(w, "a reply is 1 to 1000 characters", http.StatusBadRequest)
		return
	}
	if in.Key == "" || len(in.Key) > 100 || !known[in.App] || in.ConversationID == "" {
		http.Error(w, "needs app, conversationId and key (1 to 100 characters)", http.StatusBadRequest)
		return
	}
	now := a.set.Now()
	id := replyID(c.Person, in.Key)
	a.mu.Lock()
	defer a.mu.Unlock()
	if prev, found, err := find[Reply](a.s, tblReplies, id); err != nil {
		fail(w, err)
		return
	} else if found {
		send(w, http.StatusOK, map[string]string{"id": id, "status": prev.V.Status})
		return
	}
	msgs, err := live[Message](a.s, tblMessages)
	if err != nil {
		fail(w, err)
		return
	}
	var turns []Turn
	reps, err := live[Reply](a.s, tblReplies)
	if err != nil {
		fail(w, err)
		return
	}
	recent := 0
	for _, rr := range msgs {
		if rr.V.Owner == c.Person && rr.V.App == in.App && rr.V.ConversationID == in.ConversationID {
			turns = append(turns, Turn{PostedAt: rr.V.PostedAt, FromSelf: rr.V.FromSelf, CanReply: rr.V.CanReply})
		}
	}
	for _, rr := range reps {
		if rr.V.Owner == c.Person && rr.V.App == in.App && rr.V.ConversationID == in.ConversationID && now-rr.V.CreatedAt < hourMs {
			recent++
		}
	}
	if !ReplyAllowed(turns, now) {
		http.Error(w, "this conversation cannot be answered here: open it in the app", http.StatusConflict)
		return
	}
	if recent >= repliesPerHour {
		http.Error(w, "too many replies to this conversation this hour", http.StatusTooManyRequests)
		return
	}
	device := c.Device
	if device == "" {
		device = "phone"
	}
	rep := Reply{ID: id, App: in.App, ConversationID: in.ConversationID, Text: text, Status: "queued",
		CreatedAt: now, Device: device, Owner: c.Person, Shared: false}
	if err := a.writeReply(id, now, device, rep); err != nil {
		fail(w, err)
		return
	}
	send(w, http.StatusOK, map[string]string{"id": id, "status": "queued"})
}

// GET /v1/inbox/replies?status=queued: the phone's queue, oldest first. Late replies expire first (rule 8), so an
// expired one is never handed out.
func (a *api) queued(w http.ResponseWriter, r *http.Request) {
	c, ok := a.personal(w, r)
	if !ok || !a.needKey(w) {
		return
	}
	if r.URL.Query().Get("status") != "queued" {
		http.Error(w, "status must be queued", http.StatusBadRequest)
		return
	}
	now := a.set.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	reps, err := live[Reply](a.s, tblReplies)
	if err != nil {
		fail(w, err)
		return
	}
	out := []Reply{}
	for _, rr := range reps {
		v := rr.V
		if v.Owner != c.Person || v.Status != "queued" {
			continue
		}
		if ReplyExpired(v.CreatedAt, now) {
			plain, err := mapReply(v, a.open)
			if err == nil {
				plain.Status, plain.Detail = "expired", "Expired unsent after 10 min"
				err = a.writeReply(rr.ID, stamp(now, rr.At), hubDevice, plain)
			}
			if err != nil {
				fail(w, err)
				return
			}
			continue
		}
		plain, err := mapReply(v, a.open)
		if err != nil {
			fail(w, err)
			return
		}
		out = append(out, plain)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	send(w, http.StatusOK, out)
}

// POST /v1/inbox/replies/{id}: the phone reports sent or failed. Only a queued reply can move on.
func (a *api) replyResult(w http.ResponseWriter, r *http.Request) {
	c, ok := a.personal(w, r)
	if !ok || !a.needKey(w) {
		return
	}
	var in struct {
		Status string `json:"status"`
		Detail string `json:"detail"`
		At     int64  `json:"at"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Status != "sent" && in.Status != "failed" {
		http.Error(w, `status must be "sent" or "failed"`, http.StatusBadRequest)
		return
	}
	now := a.set.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	rr, found, err := find[Reply](a.s, tblReplies, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if !found || rr.V.Owner != c.Person {
		http.NotFound(w, r)
		return
	}
	if rr.V.Status != "queued" {
		http.Error(w, "the reply is already "+rr.V.Status, http.StatusConflict)
		return
	}
	v, err := mapReply(rr.V, a.open)
	if err != nil {
		fail(w, err)
		return
	}
	v.Status = in.Status
	v.Detail = short(in.Detail, 200)
	if in.Status == "sent" {
		at := in.At
		if at <= 0 {
			at = now
		}
		v.SentAt = &at
	}
	if err := a.writeReply(rr.ID, stamp(now, rr.At), c.Device, v); err != nil {
		fail(w, err)
		return
	}
	send(w, http.StatusOK, v)
}

// PUT /v1/inbox/people/{app}/{conversationId}: mark a conversation important (or not).
func (a *api) person(w http.ResponseWriter, r *http.Request) {
	c, ok := a.personal(w, r)
	if !ok {
		return
	}
	app, convID := r.PathValue("app"), r.PathValue("conversationId")
	var in struct {
		Important *bool `json:"important"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !known[app] || convID == "" || len(convID) > 200 || in.Important == nil {
		http.Error(w, "needs a known app, a conversationId and important (true or false)", http.StatusBadRequest)
		return
	}
	id := app + ":" + convID
	now := a.set.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	prev, found, err := find[Person](a.s, tblPeople, id)
	if err != nil {
		fail(w, err)
		return
	}
	if found && prev.V.Owner != c.Person {
		http.NotFound(w, r)
		return
	}
	p := Person{ID: id, App: app, ConversationID: convID, Important: *in.Important, Owner: c.Person, Shared: false}
	at := now
	if found {
		at = stamp(now, prev.At)
	}
	if err := put(a.s, tblPeople, id, at, c.Device, p); err != nil {
		fail(w, err)
		return
	}
	send(w, http.StatusOK, p)
}
