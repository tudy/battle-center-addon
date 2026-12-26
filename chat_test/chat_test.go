package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
)

// phone is a pretend Google Messages: it answers like the real one and reaches no network.
type phone struct {
	mu   sync.Mutex
	say  func(any)
	all  []*gmproto.Message // newest first
	sent []*gmproto.SendMessageRequest
	hit  []gmproto.SendReactionRequest_Action
	read string
	fail error
	gone bool
}

func msg(id, conv string, at int64, s gmproto.MessageStatusType, text string) *gmproto.Message {
	return &gmproto.Message{MessageID: id, ConversationID: conv, Timestamp: at * 1e6, Type: 4, MessageStatus: &gmproto.MessageStatus{Status: s},
		MessageInfo: []*gmproto.MessageInfo{{Data: &gmproto.MessageInfo_MessageContent{MessageContent: &gmproto.MessageContent{Content: text}}}}}
}

func pretend(n int) *phone {
	p := &phone{}
	now := time.Now().Unix()
	for i := range n {
		s, t := gmproto.MessageStatusType_INCOMING_COMPLETE, "Older text number "
		if i%3 == 1 {
			s, t = gmproto.MessageStatusType_OUTGOING_DISPLAYED, "My older answer number "
		}
		p.all = append(p.all, msg(fmt.Sprint("m", n-i), "one", now-int64(i)*7200, s, fmt.Sprint(t, n-i)))
	}
	return p
}

func (p *phone) Connect(context.Context) error { return nil }
func (p *phone) Disconnect()                   { p.mu.Lock(); p.gone = true; p.mu.Unlock() }
func (p *phone) Unpair(context.Context) error  { return nil }
func (p *phone) ListConversations(context.Context, *gmproto.ListConversationsRequest) (*gmproto.ListConversationsResponse, error) {
	return &gmproto.ListConversationsResponse{Conversations: []*gmproto.Conversation{{ConversationID: "one", Name: "Sam Example"}, {ConversationID: "two", Name: "Dentist"}, {ConversationID: "g", Name: "Climbing", IsGroupChat: true}}}, nil
}
func (p *phone) GetConversation(_ context.Context, id string) (*gmproto.Conversation, error) {
	return &gmproto.Conversation{ConversationID: id, Name: "Sam Example", Type: gmproto.ConversationType_RCS, DefaultOutgoingID: "me", IsGroupChat: id == "g",
		Participants: []*gmproto.Participant{{IsMe: true, SimPayload: &gmproto.SIMPayload{SIMNumber: 7}}}}, nil
}
func (p *phone) FetchMessages(_ context.Context, _ string, n int64, c *gmproto.Cursor) (*gmproto.ListMessagesResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	i := 0
	for c != nil && i < len(p.all) && p.all[i].Timestamp >= c.LastItemTimestamp {
		i++
	}
	l := p.all[i:min(i+int(n), len(p.all))]
	r := &gmproto.ListMessagesResponse{Messages: l}
	if len(l) > 0 {
		r.Cursor = &gmproto.Cursor{LastItemID: l[len(l)-1].MessageID, LastItemTimestamp: l[len(l)-1].Timestamp}
	}
	return r, nil
}
func (p *phone) SendMessage(_ context.Context, r *gmproto.SendMessageRequest) (*gmproto.SendMessageResponse, error) {
	p.mu.Lock()
	p.sent = append(p.sent, r)
	n, err := len(p.sent), p.fail
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	step := func(s gmproto.MessageStatusType) {
		m := msg(fmt.Sprint("s", n), r.ConversationID, time.Now().Unix(), s, "")
		m.TmpID, m.MessageInfo = r.TmpID, r.MessagePayload.MessageInfo
		p.say(&libgm.WrappedMessage{Message: m})
	}
	step(gmproto.MessageStatusType_OUTGOING_SENDING)
	step(gmproto.MessageStatusType_OUTGOING_COMPLETE)
	step(gmproto.MessageStatusType_OUTGOING_DISPLAYED)
	return &gmproto.SendMessageResponse{Status: gmproto.SendMessageResponse_SUCCESS}, nil
}
func (p *phone) SendReaction(_ context.Context, r *gmproto.SendReactionRequest) (*gmproto.SendReactionResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hit = append(p.hit, r.Action)
	m := msg(r.MessageID, "one", time.Now().Unix(), gmproto.MessageStatusType_INCOMING_COMPLETE, "Landed early, getting coffee")
	if r.Action != gmproto.SendReactionRequest_REMOVE {
		m.Reactions = []*gmproto.ReactionEntry{{Data: r.ReactionData, ParticipantIDs: []string{"me"}}}
	}
	p.say(&libgm.WrappedMessage{Message: m})
	return &gmproto.SendReactionResponse{Success: true}, nil
}
func (p *phone) MarkRead(_ context.Context, _, id string) error { p.read = id; return nil }
func (p *phone) SetActiveSession(context.Context) error {
	p.say(&gmproto.UserAlertEvent{AlertType: gmproto.AlertType_BROWSER_ACTIVE})
	return nil
}
func (p *phone) UploadMedia(_ context.Context, _ []byte, _, mime string) (*gmproto.MediaContent, error) {
	return &gmproto.MediaContent{MediaID: "up", MimeType: mime}, nil
}

var dot, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")

func (p *phone) DownloadMedia(context.Context, string, []byte) (io.ReadCloser, int64, error) {
	return io.NopCloser(bytes.NewReader(dot)), int64(len(dot)), nil
}

func setup(t *testing.T, p *phone) *chat {
	c := newChat(t.TempDir())
	c.open = func(_ *libgm.AuthData, h func(any)) google { p.say = h; return p }
	ad := libgm.NewAuthData()
	ad.SetCookies(map[string]string{"SID": "secret"})
	c.connect(ad, "")
	return c
}

func must(t *testing.T, ok bool, what string) {
	t.Helper()
	if !ok {
		t.Fatal(what)
	}
}

func said(c *chat) string {
	s := ""
	for _, n := range c.diary {
		s += n.What + "\n"
	}
	return s
}

var ctx = context.Background()

func TestHistoryGoesBackToTheFirstText(t *testing.T) {
	c := setup(t, pretend(120))
	must(t, c.pick(ctx, "g") != nil, "a group was accepted")
	must(t, c.pick(ctx, "one") == nil, "pick failed")
	for i := 0; !c.start && i < 9; i++ {
		must(t, c.older(ctx) == nil, "older failed")
	}
	l := lines(c.sorted())
	must(t, len(l) == 120 && l[0].ID == "m1" && l[119].ID == "m120", fmt.Sprint("want all 120 in order, got ", len(l)))
}

func TestSendReactRead(t *testing.T) {
	p := pretend(5)
	c := setup(t, p)
	must(t, c.pick(ctx, "one") == nil, "pick failed")
	h := routes(c)
	post := func(path, body string) int {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("X-Chat-Test", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	must(t, post("/api/send", `{"text":"Hello 👋"}`) == 200, "send failed")
	s := p.sent[0]
	must(t, s.ConversationID == "one" && s.SIMPayload.GetSIMNumber() == 7 && s.MessagePayload.ParticipantID == "me", "sent to the wrong place")
	must(t, strings.Contains(said(c), "Read by RCS") && !strings.Contains(said(c), "from Google Messages"), said(c))
	must(t, post("/api/send", `{"text":" "}`) != 200 && len(p.sent) == 1, "an empty text went out")
	must(t, post("/api/photo", string(dot)) == 200 && len(p.sent) == 2, "photo failed")
	must(t, post("/api/photo", "<script>") != 200 && len(p.sent) == 2, "a file that is no photo went out")
	for range 2 {
		must(t, post("/api/react", `{"id":"m5","emoji":"❤️"}`) == 200, "reaction failed")
	}
	must(t, p.hit[0] == gmproto.SendReactionRequest_ADD && p.hit[1] == gmproto.SendReactionRequest_REMOVE, "the second tap must take it off")
	must(t, p.read == "", "marked read without being asked")
	must(t, post("/api/read", `{}`) == 200 && p.read != "", "read failed")
	p.fail = errors.New("timeout")
	must(t, post("/api/send", `{"text":"once"}`) != 200 && len(p.sent) == 3, "a doubtful text must go out once, and say so")
}

func TestOtherChatsAndTextsStayOut(t *testing.T) {
	c := setup(t, pretend(3))
	must(t, c.pick(ctx, "one") == nil, "pick failed")
	c.event(&libgm.WrappedMessage{Message: msg("x", "two", 1, gmproto.MessageStatusType_INCOMING_COMPLETE, "private words")})
	c.event(&libgm.WrappedMessage{Message: msg("y", "one", 2, gmproto.MessageStatusType_OUTGOING_COMPLETE, "typed words")})
	must(t, len(c.msgs) == 4 && c.msgs["x"] == nil, "another chat was kept")
	must(t, strings.Contains(said(c), "Saw a text sent from Google Messages by RCS"), said(c))
	files, _ := filepath.Glob(filepath.Join(c.dir, "*"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		must(t, !bytes.Contains(b, []byte("words")), "text of a message is in "+f)
	}
	var b bytes.Buffer
	_, _ = quietLog{&b}.Write([]byte(`{"level":"warn","message":"odd","decrypted_data":"words"}`))
	must(t, !strings.Contains(b.String(), "words"), "text of a message is in the log")
}

func TestSignedOutDeletesTheSignIn(t *testing.T) {
	for name, e := range map[string]any{"logout": &events.GaiaLoggedOut{}, "revoked": &gmproto.RevokePairData{}, "fatal": &events.ListenFatalError{Error: events.ErrInvalidCredentials}} {
		t.Run(name, func(t *testing.T) {
			c := setup(t, pretend(3))
			must(t, c.pick(ctx, "one") == nil, "pick failed")
			f := filepath.Join(c.dir, "signin.json")
			_, err := os.Stat(f)
			must(t, err == nil, "the sign-in was not saved")
			c.event(e)
			_, err = os.Stat(f)
			must(t, os.IsNotExist(err) && c.g == nil && len(c.msgs) == 0, "something of the sign-in is left")
			c.keep()
			_, err = os.Stat(f)
			must(t, os.IsNotExist(err), "the sign-in came back")
		})
	}
}

func TestRestartAndLostConnectionKeepTheSignIn(t *testing.T) {
	p := pretend(3)
	c := setup(t, p)
	must(t, c.pick(ctx, "one") == nil, "pick failed")
	c.event(&events.ListenTemporaryError{Error: errors.New("no network")})
	must(t, !c.line && c.g != nil, "a dropped line must not sign out")
	d := newChat(c.dir)
	d.open = func(ad *libgm.AuthData, h func(any)) google {
		must(t, ad.Cookies["SID"] == "secret", "the cookies were not kept")
		return p
	}
	d.resume()
	must(t, d.conv == "one" && len(d.diary) > 0, "the chat or the diary was lost in a restart")
}

func TestDoor(t *testing.T) {
	c := setup(t, pretend(1))
	h := only(ingress, routes(c))
	get := func(from, method, path string) int {
		r := httptest.NewRequest(method, path, strings.NewReader("{}"))
		r.RemoteAddr = from + ":5"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	must(t, get("10.0.0.5", "GET", "/api/state") == 403, "open to the network")
	must(t, get(ingress, "GET", "/api/state") == 200, "closed to Home Assistant")
	must(t, get(ingress, "POST", "/api/signout") == 403, "another site could press a button")
}

// TestDemo serves the page with the pretend phone, for looking at it: DEMO=127.0.0.1:8099 go test -run Demo -timeout 0
func TestDemo(t *testing.T) {
	addr := os.Getenv("DEMO")
	if addr == "" {
		t.Skip()
	}
	p := pretend(70)
	p.all[0] = msg("m70", "one", time.Now().Unix(), gmproto.MessageStatusType_INCOMING_COMPLETE, "Landed early, getting coffee")
	p.all[2].MessageInfo = []*gmproto.MessageInfo{{Data: &gmproto.MessageInfo_MediaContent{MediaContent: &gmproto.MediaContent{MediaID: "p", MimeType: "image/png"}}}}
	c := setup(t, p)
	m := http.NewServeMux()
	m.Handle("/", routes(c))
	m.HandleFunc("/demo/{e}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("e") {
		case "other":
			c.event(&gmproto.UserAlertEvent{AlertType: gmproto.AlertType_BROWSER_INACTIVE})
		case "out":
			c.event(&events.GaiaLoggedOut{})
		case "pair":
			c.mu.Lock()
			c.pairing, c.emoji = true, "🦊"
			c.mu.Unlock()
		}
	})
	t.Fatal(http.ListenAndServe(addr, m))
}
