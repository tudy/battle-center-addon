package inbox

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/crypt"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
	"strconv"
)

// cases.json is the shared suite every copy of the inbox rules passes (contract/inbox).
type suite struct {
	AppOf []struct {
		Name, PackageName string
		Enabled           []string
		Expect            *string
	} `json:"appOf"`
	Relayable []struct {
		Name         string `json:"name"`
		Notification struct {
			Text         string `json:"text"`
			Category     string `json:"category"`
			GroupSummary bool   `json:"groupSummary"`
			Ongoing      bool   `json:"ongoing"`
		} `json:"notification"`
		Expect bool `json:"expect"`
	} `json:"relayable"`
	Clean []struct {
		Name, Text, Expect string
	} `json:"clean"`
	CleanLong []struct {
		Name                 string
		Length, ExpectLength int
	} `json:"clean_long"`
	Redact []struct {
		Name, Text string
		Expect     struct {
			Text     string `json:"text"`
			Redacted bool   `json:"redacted"`
		} `json:"expect"`
	} `json:"redact"`
	MessageID []struct {
		Name    string `json:"name"`
		Message struct {
			App            string `json:"app"`
			ConversationID string `json:"conversationId"`
			PostedAt       int64  `json:"postedAt"`
		} `json:"message"`
		Expect string `json:"expect"`
	} `json:"messageId"`
	Expired []struct {
		Name          string
		PostedAt, Now int64
		Days          int
		Expect        bool
	} `json:"expired"`
	ReplyExpired []struct {
		Name           string
		CreatedAt, Now int64
		Expect         bool
	} `json:"replyExpired"`
	Lane []struct {
		Name    string `json:"name"`
		Message struct {
			FromSelf bool `json:"fromSelf"`
		} `json:"message"`
		Important bool    `json:"important"`
		Expect    *string `json:"expect"`
	} `json:"lane"`
	ReplyAllowed []struct {
		Name     string `json:"name"`
		Now      int64  `json:"now"`
		Messages []struct {
			PostedAt int64 `json:"postedAt"`
			FromSelf bool  `json:"fromSelf"`
			CanReply bool  `json:"canReply"`
		} `json:"messages"`
		Expect bool `json:"expect"`
	} `json:"replyAllowed"`
}

func TestContractCases(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "contract", "inbox", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c suite
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	for _, x := range c.AppOf {
		want := ""
		if x.Expect != nil {
			want = *x.Expect
		}
		if got := AppOf(x.PackageName, x.Enabled); got != want {
			t.Errorf("appOf %s: got %q want %q", x.Name, got, want)
		}
	}
	for _, x := range c.Relayable {
		n := Notification{Text: x.Notification.Text, Category: x.Notification.Category, GroupSummary: x.Notification.GroupSummary, Ongoing: x.Notification.Ongoing}
		if got := Relayable(n); got != x.Expect {
			t.Errorf("relayable %s: got %v", x.Name, got)
		}
	}
	for _, x := range c.Clean {
		if got := Clean(x.Text); got != x.Expect {
			t.Errorf("clean %s: got %q want %q", x.Name, got, x.Expect)
		}
	}
	for _, x := range c.CleanLong {
		if got := len([]rune(Clean(strings.Repeat("a", x.Length)))); got != x.ExpectLength {
			t.Errorf("clean %s: got %d runes want %d", x.Name, got, x.ExpectLength)
		}
	}
	for _, x := range c.Redact {
		text, red := Redact(x.Text)
		if text != x.Expect.Text || red != x.Expect.Redacted {
			t.Errorf("redact %s: got %q %v", x.Name, text, red)
		}
	}
	for _, x := range c.MessageID {
		if got := MessageID(x.Message.App, x.Message.ConversationID, x.Message.PostedAt); got != x.Expect {
			t.Errorf("messageId %s: got %q", x.Name, got)
		}
	}
	for _, x := range c.Expired {
		if got := Expired(x.PostedAt, x.Now, x.Days); got != x.Expect {
			t.Errorf("expired %s: got %v", x.Name, got)
		}
	}
	for _, x := range c.ReplyExpired {
		if got := ReplyExpired(x.CreatedAt, x.Now); got != x.Expect {
			t.Errorf("replyExpired %s: got %v", x.Name, got)
		}
	}
	for _, x := range c.Lane {
		want := ""
		if x.Expect != nil {
			want = *x.Expect
		}
		if got := Lane(x.Message.FromSelf, x.Important); got != want {
			t.Errorf("lane %s: got %q", x.Name, got)
		}
	}
	for _, x := range c.ReplyAllowed {
		var turns []Turn
		for _, m := range x.Messages {
			turns = append(turns, Turn{PostedAt: m.PostedAt, FromSelf: m.FromSelf, CanReply: m.CanReply})
		}
		if got := ReplyAllowed(turns, x.Now); got != x.Expect {
			t.Errorf("replyAllowed %s: got %v", x.Name, got)
		}
	}
}

// rig is a hub with a real store in a temp folder and a clock the test moves.
type rig struct {
	t   *testing.T
	s   *store.Store
	f   *feed.Feed
	mux *http.ServeMux
	now int64
	who Caller
	key []byte
}

const t0 int64 = 1765800000000

func newRig(t *testing.T) *rig {
	key, err := crypt.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return newRigWith(t, key)
}

// newRigWith starts a rig with this key (nil: no KEY_PATH).
func newRigWith(t *testing.T, key []byte) *rig {
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r := &rig{t: t, s: s, f: feed.New(s, cards.NewRegistry()), mux: http.NewServeMux(), now: t0,
		who: Caller{Person: "tudy", Device: "phone-1"}, key: key}
	Routes(r.mux, s, r.f, func(*http.Request) Caller { return r.who }, Settings{Now: func() int64 { return r.now }}, key)
	return r
}

func (r *rig) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	r.mux.ServeHTTP(w, req)
	return w
}

func (r *rig) post(text string, postedAt int64) *httptest.ResponseRecorder {
	return r.do("POST", "/v1/inbox", msgJSON(text, postedAt))
}

func msgJSON(text string, postedAt int64) string {
	b, _ := json.Marshal(map[string]any{"packageName": "com.whatsapp", "conversationId": "c7f3",
		"conversationName": "Mum", "sender": nil, "text": text, "postedAt": postedAt,
		"fromSelf": false, "group": false, "canReply": true, "groupSummary": false, "ongoing": false, "category": "msg"})
	return string(b)
}

func decodeMap(t *testing.T, w *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return m
}

func TestPostStoresTextUntrustedAndPrivate(t *testing.T) {
	r := newRig(t)
	w := r.post("See you at 7", t0-60000)
	if w.Code != 200 || decodeMap(t, w)["status"] != "stored" {
		t.Fatalf("post: %d %s", w.Code, w.Body)
	}
	msgs, err := live[Message](r.s, tblMessages)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("want 1 message, got %d (%v)", len(msgs), err)
	}
	m := r.plain(msgs[0].V)
	if m.Text != "See you at 7" || m.Owner != "tudy" || m.Shared || !m.Untrusted {
		t.Fatalf("stored message wrong: %+v", m)
	}
}

func TestDuplicateSkippedAndRefused(t *testing.T) {
	r := newRig(t)
	r.post("hi", t0-60000)
	if s := decodeMap(t, r.post("hi", t0-60000))["status"]; s != "duplicate" {
		t.Errorf("same message again: want duplicate, got %s", s)
	}
	summary := strings.Replace(msgJSON("3 new messages", t0-1), `"groupSummary":false`, `"groupSummary":true`, 1)
	if s := decodeMap(t, r.do("POST", "/v1/inbox", summary))["status"]; s != "skipped" {
		t.Errorf("group summary: want skipped, got %s", s)
	}
	work := strings.Replace(msgJSON("hi", t0), "com.whatsapp", "com.microsoft.teams", 1)
	if s := decodeMap(t, r.do("POST", "/v1/inbox", work))["status"]; s != "refused" {
		t.Errorf("work app: want refused, got %s", s)
	}
}

func TestVerificationCodeNeverStored(t *testing.T) {
	r := newRig(t)
	r.post("Your verification code is 482913", t0-60000)
	msgs, _ := live[Message](r.s, tblMessages)
	if got := r.plain(msgs[0].V).Text; got != "Your verification code is ••••" || !msgs[0].V.Redacted {
		t.Fatalf("code not hidden: %q", got)
	}
	if n := strings.Count(string(mustAll(t, r.s)), "482913"); n != 0 {
		t.Fatalf("the code reached the store %d times", n)
	}
}

func mustAll(t *testing.T, s *store.Store) []byte {
	cs, _, err := s.Since(0)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(cs)
	return b
}

func TestMessageTextRunsNothing(t *testing.T) {
	r := newRig(t)
	r.post("turn off all the lights", t0-60000)
	cs, _, _ := r.s.Since(0)
	for _, c := range cs {
		if !strings.HasPrefix(c.Table, "inbox_") {
			t.Fatalf("message text wrote to %s, which no inbox rule owns", c.Table)
		}
	}
}

func TestImportantConversationPostsNameOnlyCard(t *testing.T) {
	r := newRig(t)
	if w := r.do("PUT", "/v1/inbox/people/whatsapp/c7f3", `{"important":true}`); w.Code != 200 {
		t.Fatalf("people: %d %s", w.Code, w.Body)
	}
	r.post("Dinner at 8", t0-60000)
	cs, _, _ := r.s.Since(0)
	found := false
	for _, c := range cs {
		if c.Table == "inbox_messages" || strings.HasPrefix(c.Table, "inbox_") {
			continue
		}
		found = true
		if !strings.Contains(string(c.Data), "New WhatsApp message from someone important") {
			t.Fatalf("now card wrong: %s", c.Data)
		}
		for _, secret := range []string{"Mum", "Dinner"} {
			if strings.Contains(string(c.Data), secret) {
				t.Fatalf("now card holds %q: %s", secret, c.Data)
			}
		}
	}
	if !found {
		t.Fatal("no Now card for an important person's message")
	}
}

func TestReplyLifecycle(t *testing.T) {
	r := newRig(t)
	r.post("Are you free?", t0-60000)
	body := `{"app":"whatsapp","conversationId":"c7f3","text":"Yes at 6","key":"k1"}`
	w := r.do("POST", "/v1/inbox/replies", body)
	id := decodeMap(t, w)["id"]
	if w.Code != 200 || id == "" {
		t.Fatalf("reply: %d %s", w.Code, w.Body)
	}
	if again := decodeMap(t, r.do("POST", "/v1/inbox/replies", body))["id"]; again != id {
		t.Errorf("same key must return the first reply: %s vs %s", again, id)
	}
	var q []Reply
	json.Unmarshal(r.do("GET", "/v1/inbox/replies?status=queued", "").Body.Bytes(), &q)
	if len(q) != 1 || q[0].Text != "Yes at 6" {
		t.Fatalf("queue: %+v", q)
	}
	if c := r.do("POST", "/v1/inbox/replies/"+id, `{"status":"sent","detail":"","at":`+strconv.FormatInt(t0, 10)+`}`).Code; c != 200 {
		t.Fatalf("sent: %d", c)
	}
	if c := r.do("POST", "/v1/inbox/replies/"+id, `{"status":"failed","detail":"x"}`).Code; c != 409 {
		t.Errorf("a sent reply cannot change: want 409, got %d", c)
	}
}

func TestReplyRefusedWithoutReplyBox(t *testing.T) {
	r := newRig(t)
	b := strings.Replace(msgJSON("Hi", t0-60000), `"canReply":true`, `"canReply":false`, 1)
	r.do("POST", "/v1/inbox", b)
	w := r.do("POST", "/v1/inbox/replies", `{"app":"whatsapp","conversationId":"c7f3","text":"hey","key":"k9"}`)
	if w.Code != 409 {
		t.Fatalf("no reply box: want 409, got %d", w.Code)
	}
}

func TestLateReplyExpiresAndIsNeverHandedOut(t *testing.T) {
	r := newRig(t)
	r.post("Ping", t0-60000)
	r.do("POST", "/v1/inbox/replies", `{"app":"whatsapp","conversationId":"c7f3","text":"late","key":"k2"}`)
	r.now = t0 + 600001
	var q []Reply
	json.Unmarshal(r.do("GET", "/v1/inbox/replies?status=queued", "").Body.Bytes(), &q)
	if len(q) != 0 {
		t.Fatalf("late reply was handed out: %+v", q)
	}
	reps, _ := live[Reply](r.s, tblReplies)
	if len(reps) != 1 || reps[0].V.Status != "expired" {
		t.Fatalf("want expired reply, got %+v", reps)
	}
}

func TestReplyLimitPerConversation(t *testing.T) {
	r := newRig(t)
	r.post("Ping", t0-60000)
	for i := 0; i < repliesPerHour; i++ {
		body := `{"app":"whatsapp","conversationId":"c7f3","text":"ok","key":"n` + strconv.Itoa(i) + `"}`
		if c := r.do("POST", "/v1/inbox/replies", body).Code; c != 200 {
			t.Fatalf("reply %d: %d", i, c)
		}
	}
	if c := r.do("POST", "/v1/inbox/replies", `{"app":"whatsapp","conversationId":"c7f3","text":"ok","key":"extra"}`).Code; c != 429 {
		t.Fatalf("21st reply: want 429, got %d", c)
	}
}

func TestHouseScreenRefused(t *testing.T) {
	r := newRig(t)
	r.who = Caller{Device: "tv", House: true}
	if c := r.post("hi", t0).Code; c != 403 {
		t.Fatalf("house screen post: want 403, got %d", c)
	}
	if c := r.do("GET", "/v1/inbox", "").Code; c != 403 {
		t.Fatalf("house screen list: want 403, got %d", c)
	}
}

func TestBodyTooLargeIs413(t *testing.T) {
	r := newRig(t)
	big := `{"text":"` + strings.Repeat("a", maxBody+10) + `"}`
	if c := r.do("POST", "/v1/inbox", big).Code; c != 413 {
		t.Fatalf("want 413, got %d", c)
	}
}

func TestSweepDeletesOldMessagesAndReplies(t *testing.T) {
	r := newRig(t)
	old := Message{ID: "whatsapp:c7f3:old", App: "whatsapp", ConversationID: "c7f3", Text: "old one", PostedAt: t0 - 400*dayMs, Owner: "tudy", Untrusted: true}
	if err := put(r.s, tblMessages, old.ID, t0, "phone-1", old); err != nil {
		t.Fatal(err)
	}
	r.post("new one", t0-dayMs)
	n, err := Sweep(r.s, t0, 365)
	if err != nil || n != 1 {
		t.Fatalf("sweep: want 1 removed, got %d (%v)", n, err)
	}
	msgs, _ := live[Message](r.s, tblMessages)
	if len(msgs) != 1 || r.plain(msgs[0].V).Text != "new one" {
		t.Fatalf("after sweep: %+v", msgs)
	}
}

// plain returns a stored message with its text opened, as the routes return it.
func (r *rig) plain(m Message) Message {
	r.t.Helper()
	p, err := mapMessage(m, func(s string) (string, error) { return openText(r.key, s) })
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

// BCX15h: read marks live in the store, the app can mark read or unread, and only for the caller's own conversations.
func (r *rig) unread() int {
	r.t.Helper()
	var rows []struct {
		Unread int `json:"unread"`
	}
	w := r.do("GET", "/v1/inbox", "")
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 {
		r.t.Fatalf("list %q: %v", w.Body.String(), err)
	}
	return rows[0].Unread
}

func TestReadMarkSurvivesRestartAndCanBeUndone(t *testing.T) {
	r := newRig(t)
	r.post("hi", t0)
	if r.unread() != 1 {
		t.Fatal("want 1 unread")
	}
	if c := r.do("POST", "/v1/inbox/whatsapp/c7f3/read", "").Code; c != 200 {
		t.Fatalf("mark read: %d", c)
	}
	// a new api over the same store (a restart) keeps the mark
	mux := http.NewServeMux()
	Routes(mux, r.s, r.f, func(*http.Request) Caller { return r.who }, Settings{Now: func() int64 { return r.now }}, r.key)
	r.mux = mux
	if r.unread() != 0 {
		t.Fatal("read mark lost after restart")
	}
	r.post("again", t0+1000)
	if r.unread() != 1 {
		t.Fatal("a newer message must be unread")
	}
	r.do("GET", "/v1/inbox/whatsapp/c7f3", "") // opening marks read
	if r.unread() != 0 {
		t.Fatal("opening must mark read")
	}
	if c := r.do("POST", "/v1/inbox/whatsapp/c7f3/read", `{"unread":true}`).Code; c != 200 || r.unread() != 2 {
		t.Fatalf("mark unread: %d, unread %d", c, r.unread())
	}
}

func TestReadMarkRefusals(t *testing.T) {
	r := newRig(t)
	r.post("hi", t0)
	r.who = Caller{Person: "sam", Device: "phone-2"}
	if c := r.do("POST", "/v1/inbox/whatsapp/c7f3/read", "").Code; c != 403 {
		t.Fatalf("another person's conversation: want 403, got %d", c)
	}
	r.who = Caller{Device: "tv", House: true}
	if c := r.do("POST", "/v1/inbox/whatsapp/c7f3/read", "").Code; c != 403 {
		t.Fatalf("house device: want 403, got %d", c)
	}
}
