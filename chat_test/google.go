package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"go.mau.fi/util/exhttp"
)

// google is the part of libgm the test uses, so the tests and the demo can put a pretend phone behind the page.
type google interface {
	ListConversations(context.Context, *gmproto.ListConversationsRequest) (*gmproto.ListConversationsResponse, error)
	GetConversation(context.Context, string) (*gmproto.Conversation, error)
	FetchMessages(context.Context, string, int64, *gmproto.Cursor) (*gmproto.ListMessagesResponse, error)
	SendMessage(context.Context, *gmproto.SendMessageRequest) (*gmproto.SendMessageResponse, error)
	SendReaction(context.Context, *gmproto.SendReactionRequest) (*gmproto.SendReactionResponse, error)
	MarkRead(ctx context.Context, conversationID, messageID string) error
	SetActiveSession(context.Context) error
	UploadMedia(ctx context.Context, data []byte, name, mime string) (*gmproto.MediaContent, error)
	DownloadMedia(ctx context.Context, id string, key []byte) (io.ReadCloser, int64, error)
	Connect(context.Context) error
	Disconnect()
	Unpair(context.Context) error
}

// quietLog keeps only libgm's own sentence and error: its other fields can hold message text.
type quietLog struct{ w io.Writer }

func (q quietLog) Write(p []byte) (int, error) {
	var l struct{ Level, Message, Error string }
	if json.Unmarshal(p, &l) == nil {
		fmt.Fprintln(q.w, "google", l.Level+":", l.Message, l.Error)
	}
	return len(p), nil
}

func newClient(ad *libgm.AuthData, handle func(any)) *libgm.Client {
	c := libgm.NewClient(ad, nil, zerolog.New(quietLog{os.Stdout}).Level(zerolog.WarnLevel), exhttp.SensibleClientSettings)
	c.SetEventHandler(handle)
	return c
}

// signIn pairs with the phone: show gets the emoji to tap in Google Messages, then it waits for that tap.
func signIn(ctx context.Context, cookies map[string]string, token string, show func(string)) (*libgm.AuthData, error) {
	for _, n := range libgm.RequiredCookies {
		if cookies[n] == "" {
			return nil, fmt.Errorf("the Google sign-in is missing %s", n)
		}
	}
	bot, err := libgm.ParseBotGuardToken(token)
	if err != nil {
		return nil, err
	}
	ad := libgm.NewAuthData()
	ad.SetCookies(cookies)
	c := newClient(ad, nil)
	defer c.Disconnect()
	if err := c.FetchConfig(ctx); err != nil {
		return nil, err
	}
	emoji, s, err := c.StartGaiaPairing(ctx, ctx, bot)
	if err != nil {
		return nil, err
	}
	show(emoji)
	if _, err := c.FinishGaiaPairing(ctx, s); err != nil {
		return nil, err
	}
	return ad, nil
}

// signedOut tells a sign-in Google ended from a connection that only dropped.
func signedOut(err error) bool {
	var h events.HTTPError
	return errors.Is(err, events.ErrRequestedEntityNotFound) || errors.Is(err, events.ErrInvalidCredentials) ||
		errors.Is(err, libgm.ErrPairingKeysRejected) || errors.Is(err, libgm.ErrPairingPermissionDenied) ||
		errors.As(err, &h) && h.Action == "polling" && h.Resp.StatusCode == http.StatusUnauthorized
}

// save writes through a second file, so a power cut never leaves half a sign-in.
func save(dir, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".new", p)
}

func load(dir, name string, v any) error {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func incoming(m *gmproto.Message) bool {
	s := m.GetMessageStatus().GetStatus()
	return s >= 100 && s < 200
}

// how is what the page shows under a sent text.
func how(m *gmproto.Message) string {
	switch s := m.GetMessageStatus().GetStatus(); {
	case incoming(m):
		return ""
	case s == gmproto.MessageStatusType_OUTGOING_DISPLAYED:
		return "Read"
	case s == gmproto.MessageStatusType_OUTGOING_DELIVERED:
		return "Delivered"
	case s == gmproto.MessageStatusType_OUTGOING_COMPLETE:
		return "Sent"
	case strings.Contains(s.String(), "FAILED") || s == gmproto.MessageStatusType_OUTGOING_CANCELED:
		return "Not sent"
	default:
		return "Sending"
	}
}

const (
	callTime = 60 * time.Second
	pairTime = 5 * time.Minute
)
