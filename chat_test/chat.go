package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/util"
)

// note is one line of the test's diary: when and what kind, never what was said.
type note struct {
	At   int64  `json:"at"`
	What string `json:"what"`
}

// chat holds the one chosen conversation, in memory only. On disk: the sign-in, the conversation's id and the diary.
type chat struct {
	mu      sync.Mutex
	dir     string
	g       google
	auth    *libgm.AuthData
	open    func(*libgm.AuthData, func(any)) google
	pairing bool
	emoji   string
	problem string
	conv    string
	name    string
	info    *gmproto.Conversation
	msgs    map[string]*gmproto.Message
	mine    map[string]bool // temporary ids of texts sent from this page
	cursor  *gmproto.Cursor
	start   bool // the first message ever is loaded
	line    bool // the connection to Google is up
	phone   bool // the phone answers
	active  bool // no other browser took over
	typing  time.Time
	rev     int
	diary   []note
	saving  sync.Mutex
}

func newChat(dir string) *chat {
	c := &chat{dir: dir, open: func(ad *libgm.AuthData, h func(any)) google { return newClient(ad, h) }}
	c.forget()
	_ = load(dir, "diary.json", &c.diary)
	return c
}

func (c *chat) forget() {
	c.g, c.auth, c.conv, c.name, c.info, c.cursor = nil, nil, "", "", nil, nil
	c.msgs, c.mine = map[string]*gmproto.Message{}, map[string]bool{}
	c.start, c.line, c.phone, c.active = false, false, true, true
	c.rev++
}

// write adds to the diary; the caller holds mu.
func (c *chat) write(what string) {
	c.diary = append(c.diary, note{time.Now().Unix(), what})
	if n := len(c.diary); n > 1000 {
		c.diary = c.diary[n-1000:]
	}
	fmt.Println(what)
	if err := save(c.dir, "diary.json", c.diary); err != nil {
		fmt.Println("cannot save the diary:", err)
	}
	c.rev++
}

func (c *chat) keep() {
	c.saving.Lock()
	defer c.saving.Unlock()
	c.mu.Lock()
	ad := c.auth
	c.mu.Unlock()
	if ad == nil {
		return
	}
	if err := save(c.dir, "signin.json", ad); err != nil {
		fmt.Println("cannot save the sign-in:", err)
	}
}

func (c *chat) wipe() {
	c.saving.Lock()
	defer c.saving.Unlock()
	for _, n := range []string{"signin.json", "chat.json"} {
		if err := os.Remove(filepath.Join(c.dir, n)); err != nil && !os.IsNotExist(err) {
			fmt.Println("cannot delete", n, err)
		}
	}
}

// resume connects again with the saved sign-in after a restart.
func (c *chat) resume() {
	ad := libgm.NewAuthData()
	if load(c.dir, "signin.json", ad) != nil {
		return
	}
	var id string
	_ = load(c.dir, "chat.json", &id)
	c.connect(ad, id)
}

func (c *chat) connect(ad *libgm.AuthData, id string) {
	c.mu.Lock()
	c.auth, c.conv = ad, id
	c.g = c.open(ad, c.event)
	g := c.g
	c.mu.Unlock()
	c.keep()
	if err := g.Connect(context.Background()); err != nil {
		c.event(&events.ListenFatalError{Error: err})
		return
	}
	c.mu.Lock()
	c.line = true
	c.write("Connected to Google")
	c.mu.Unlock()
	if id != "" {
		go c.latest()
	}
}

func (c *chat) login(cookies map[string]string, token string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pairing || c.g != nil {
		return errors.New("already signed in, or a sign-in is running")
	}
	c.pairing, c.problem = true, ""
	c.rev++
	go func() {
		ctx, stop := context.WithTimeout(context.Background(), pairTime)
		defer stop()
		ad, err := signIn(ctx, cookies, token, func(e string) {
			c.mu.Lock()
			c.emoji = e
			c.rev++
			c.mu.Unlock()
		})
		c.mu.Lock()
		c.pairing, c.emoji = false, ""
		if err != nil {
			c.problem = err.Error()
			c.write("Sign-in failed")
		}
		c.mu.Unlock()
		if err == nil {
			time.Sleep(2 * time.Second) // the phone needs a moment to save the pairing
			c.connect(ad, "")
		}
	}()
	return nil
}

// signOut unlinks this test from the phone and deletes the saved sign-in, even when Google does not answer.
func (c *chat) signOut(ctx context.Context) error {
	c.mu.Lock()
	g := c.g
	c.mu.Unlock()
	if g == nil {
		return nil
	}
	err := g.Unpair(ctx)
	g.Disconnect()
	c.lost("Signed out by you")
	return err
}

func (c *chat) lost(why string) {
	c.mu.Lock()
	if c.g == nil {
		c.mu.Unlock()
		return
	}
	c.forget()
	c.write(why)
	c.mu.Unlock()
	c.wipe()
}

// event is called by libgm one at a time and must not wait for the network.
func (c *chat) event(e any) {
	switch e := e.(type) {
	case *events.ListenFatalError:
		c.failed(e.Error)
	case *events.GaiaLoggedOut, *gmproto.RevokePairData:
		c.drop("Google or the phone signed this out")
	case *events.PingFailed:
		if signedOut(e.Error) {
			c.drop("Google signed this out")
		}
	case *events.AuthTokenRefreshed, *events.CookiesUpdated:
		go c.keep()
	case *events.ListenTemporaryError:
		c.set(&c.line, false, "Lost the connection")
	case *events.ListenRecovered:
		c.set(&c.line, true, "Connection back")
		go c.latest()
	case *events.PhoneNotResponding:
		c.set(&c.phone, false, "The phone stopped answering")
	case *events.PhoneRespondingAgain:
		c.set(&c.phone, true, "The phone answers again")
		go c.latest()
	case *events.NoDataReceived:
		go c.latest()
	case *gmproto.UserAlertEvent:
		switch e.GetAlertType() {
		case gmproto.AlertType_BROWSER_INACTIVE, gmproto.AlertType_BROWSER_INACTIVE_FROM_TIMEOUT, gmproto.AlertType_BROWSER_INACTIVE_FROM_INACTIVITY:
			c.set(&c.active, false, "Another browser took over")
		case gmproto.AlertType_BROWSER_ACTIVE:
			c.set(&c.active, true, "This is the active browser again")
			go c.latest()
		}
	case *gmproto.TypingData:
		c.mu.Lock()
		if c.conv != "" && e.GetConversationID() == c.conv {
			c.typing = time.Time{}
			if e.GetType() == gmproto.TypingTypes_STARTED_TYPING {
				c.typing = time.Now().Add(15 * time.Second)
			}
		}
		c.mu.Unlock()
	case *libgm.WrappedMessage:
		c.mu.Lock()
		c.take(e.Message, !e.IsOld)
		c.mu.Unlock()
	}
}

// drop disconnects without blocking libgm's own loop, which is the caller.
func (c *chat) drop(why string) {
	c.mu.Lock()
	g := c.g
	c.mu.Unlock()
	if g != nil {
		go g.Disconnect()
	}
	c.lost(why)
}

func (c *chat) failed(err error) {
	if signedOut(err) {
		c.drop("Google signed this out")
		return
	}
	c.set(&c.line, false, "Lost the connection")
	fmt.Println("google fatal:", err)
	c.mu.Lock()
	g := c.g
	c.mu.Unlock()
	time.AfterFunc(time.Minute, func() {
		c.mu.Lock()
		same := g != nil && c.g == g
		c.mu.Unlock()
		if !same {
			return
		}
		g.Disconnect()
		if err := g.Connect(context.Background()); err != nil {
			c.failed(err)
			return
		}
		c.set(&c.line, true, "Connection back")
		c.latest()
	})
}

func (c *chat) set(f *bool, v bool, what string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.g != nil && *f != v {
		*f = v
		c.write(what)
	}
}

// take keeps a message of the chosen chat and drops every other chat's. live is false for history. The caller holds mu.
func (c *chat) take(m *gmproto.Message, live bool) {
	if c.conv == "" || m.GetConversationID() != c.conv {
		return
	}
	id, s := m.GetMessageID(), m.GetMessageStatus().GetStatus()
	if s == gmproto.MessageStatusType_MESSAGE_DELETED {
		delete(c.msgs, id)
		c.rev++
		return
	}
	if s >= 200 || s == gmproto.MessageStatusType_OUTGOING_DRAFT {
		return
	}
	old := c.msgs[id]
	c.msgs[id] = m
	c.rev++
	if !live {
		return
	}
	kind := ""
	if m.GetType() == 4 {
		kind = " by RCS"
	}
	switch {
	case old == nil && incoming(m):
		c.write("A text came in" + kind)
	case old == nil && !c.mine[m.GetTmpID()]:
		c.write("Saw a text sent from Google Messages" + kind)
	}
	if now := how(m); now != "" && now != "Sending" && (old == nil || how(old) != now) {
		c.write(now + kind)
	}
	if len(m.GetReactions()) > len(old.GetReactions()) {
		c.write("A reaction arrived")
	}
}

func (c *chat) chosen() (google, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.g == nil || c.conv == "" {
		return nil, "", errors.New("not signed in, or no chat chosen")
	}
	return c.g, c.conv, nil
}

func (c *chat) pick(ctx context.Context, id string) error {
	c.mu.Lock()
	g := c.g
	c.mu.Unlock()
	if g == nil {
		return errors.New("not signed in")
	}
	info, err := g.GetConversation(ctx, id)
	if err != nil {
		return err
	}
	if info == nil || info.GetIsGroupChat() {
		return errors.New("pick a chat with one person")
	}
	if err := save(c.dir, "chat.json", id); err != nil {
		return err
	}
	c.mu.Lock()
	c.conv, c.name, c.info = id, info.GetName(), info
	c.mu.Unlock()
	return c.older(ctx)
}

// latest fills what was missed while the connection was down.
func (c *chat) latest() {
	g, id, err := c.chosen()
	if err != nil {
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), callTime)
	defer stop()
	info, err := g.GetConversation(ctx, id)
	if err != nil {
		fmt.Println("cannot read the chat:", err)
		return
	}
	r, err := g.FetchMessages(ctx, id, 50, nil)
	if err != nil {
		fmt.Println("cannot read the latest texts:", err)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conv != id {
		return
	}
	c.info, c.name = info, info.GetName()
	for _, m := range r.GetMessages() {
		c.take(m, false)
	}
	if c.cursor == nil {
		c.cursor, c.start = r.GetCursor(), len(r.GetMessages()) == 0 || r.GetCursor() == nil
	}
	c.rev++
}

// older loads the next 50 texts back in time.
func (c *chat) older(ctx context.Context) error {
	g, id, err := c.chosen()
	if err != nil {
		return err
	}
	c.mu.Lock()
	cur, start := c.cursor, c.start
	c.mu.Unlock()
	if start {
		return nil
	}
	r, err := g.FetchMessages(ctx, id, 50, cur)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conv != id {
		return nil
	}
	n := len(c.msgs)
	for _, m := range r.GetMessages() {
		c.take(m, false)
	}
	c.cursor = r.GetCursor()
	c.start = c.cursor == nil || len(r.GetMessages()) == 0 || len(c.msgs) == n && cur != nil
	c.rev++
	return nil
}

func (c *chat) sim() *gmproto.SIMPayload {
	if s := c.info.GetSimCard().GetSIMData().GetSIMPayload(); s != nil {
		return s
	}
	for _, p := range c.info.GetParticipants() {
		if p.GetIsMe() {
			return p.GetSimPayload()
		}
	}
	return nil
}

// send never tries twice by itself: a slow phone may still send the first one.
func (c *chat) send(ctx context.Context, part *gmproto.MessageInfo) error {
	g, id, err := c.chosen()
	if err != nil {
		return err
	}
	tmp := util.GenerateTmpID()
	c.mu.Lock()
	if c.info == nil {
		c.mu.Unlock()
		return errors.New("the chat is still loading")
	}
	c.mine[tmp] = true
	req := &gmproto.SendMessageRequest{
		ConversationID: id, TmpID: tmp, SIMPayload: c.sim(),
		MessagePayload: &gmproto.MessagePayload{
			TmpID: tmp, TmpID2: tmp, ConversationID: id, ParticipantID: c.info.GetDefaultOutgoingID(),
			MessageInfo: []*gmproto.MessageInfo{part},
		},
	}
	c.mu.Unlock()
	r, err := g.SendMessage(ctx, req)
	if err != nil {
		return fmt.Errorf("not sure it was sent, look in Google Messages before you try again (%w)", err)
	}
	if r.GetStatus() != gmproto.SendMessageResponse_SUCCESS {
		return fmt.Errorf("the phone refused to send it (%s)", r.GetStatus())
	}
	return nil
}

func (c *chat) react(ctx context.Context, id, emoji string) error {
	g, _, err := c.chosen()
	if err != nil {
		return err
	}
	c.mu.Lock()
	m, sim := c.msgs[id], c.sim()
	me := c.info.GetDefaultOutgoingID()
	c.mu.Unlock()
	if m == nil {
		return errors.New("that text is not in this chat")
	}
	do := gmproto.SendReactionRequest_ADD
	for _, r := range m.GetReactions() {
		if slices.Contains(r.GetParticipantIDs(), me) {
			do = gmproto.SendReactionRequest_SWITCH
			if r.GetData().GetUnicode() == emoji {
				do = gmproto.SendReactionRequest_REMOVE
			}
		}
	}
	r, err := g.SendReaction(ctx, &gmproto.SendReactionRequest{MessageID: id, ReactionData: gmproto.MakeReactionData(emoji), Action: do, SIMPayload: sim})
	if err == nil && !r.GetSuccess() {
		err = errors.New("the phone refused the reaction")
	}
	return err
}

func (c *chat) read(ctx context.Context) error {
	g, id, err := c.chosen()
	if err != nil {
		return err
	}
	last := ""
	for _, m := range c.sorted() {
		if incoming(m) {
			last = m.GetMessageID()
		}
	}
	if last == "" {
		return nil
	}
	return g.MarkRead(ctx, id, last)
}

func (c *chat) sorted() []*gmproto.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*gmproto.Message, 0, len(c.msgs))
	for _, m := range c.msgs {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b *gmproto.Message) int {
		return cmp.Or(cmp.Compare(a.GetTimestamp(), b.GetTimestamp()), cmp.Compare(a.GetMessageID(), b.GetMessageID()))
	})
	return out
}
