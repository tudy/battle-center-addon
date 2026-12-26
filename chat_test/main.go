// Command chat_test shows one Google Messages chat in full, to find out whether that connection lasts.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
)

//go:embed page.html
var page []byte

const (
	ingress  = "172.30.32.2" // Home Assistant's own proxy: it has already checked who is signed in
	maxPhoto = 20 << 20
)

func main() {
	c := newChat("/data")
	go c.resume()
	s := &http.Server{Addr: ":8099", Handler: only(ingress, routes(c)), ReadHeaderTimeout: 10 * time.Second}
	fmt.Println(s.ListenAndServe())
	os.Exit(1)
}

// only lets one address in: everything else on the network is refused.
func only(ip string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host, _, _ := net.SplitHostPort(r.RemoteAddr); host != ip {
			http.Error(w, "open this from Home Assistant", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

type part struct {
	Text string `json:"text,omitempty"`
	File string `json:"file,omitempty"`
	Mime string `json:"mime,omitempty"`
}

type line struct {
	ID    string   `json:"id"`
	At    int64    `json:"at"`
	Mine  bool     `json:"mine"`
	RCS   bool     `json:"rcs"`
	How   string   `json:"how"`
	Parts []part   `json:"parts"`
	React []string `json:"react"`
}

func lines(ms []*gmproto.Message) []line {
	out := []line{}
	for _, m := range ms {
		l := line{ID: m.GetMessageID(), At: m.GetTimestamp() / 1000, Mine: !incoming(m), RCS: m.GetType() == 4, How: how(m), Parts: []part{}, React: []string{}}
		for i, p := range m.GetMessageInfo() {
			if t := p.GetMessageContent(); t != nil {
				l.Parts = append(l.Parts, part{Text: t.GetContent()})
			} else if f := p.GetMediaContent(); f != nil {
				l.Parts = append(l.Parts, part{File: strconv.Itoa(i), Mime: f.GetMimeType()})
			}
		}
		for _, r := range m.GetReactions() {
			l.React = append(l.React, r.GetData().GetUnicode())
		}
		out = append(out, l)
	}
	return out
}

func routes(c *chat) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src 'self' data:; media-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'")
		_, _ = w.Write(page)
	})
	m.HandleFunc("GET /api/botguard.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = io.WriteString(w, libgm.BotGuardExtractJS)
	})
	m.HandleFunc("GET /api/state", func(w http.ResponseWriter, _ *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		step := "chat"
		switch {
		case c.pairing:
			step = "pairing"
		case c.g == nil:
			step = "out"
		case c.conv == "":
			step = "pick"
		}
		answer(w, map[string]any{
			"step": step, "emoji": c.emoji, "problem": c.problem, "name": c.name, "rev": c.rev, "line": c.line, "phone": c.phone,
			"active": c.active, "start": c.start, "typing": time.Now().Before(c.typing), "rcs": c.info.GetType() == gmproto.ConversationType_RCS, "diary": c.diary,
		}, nil)
	})
	m.HandleFunc("GET /api/messages", func(w http.ResponseWriter, _ *http.Request) { answer(w, lines(c.sorted()), nil) })
	m.HandleFunc("GET /api/chats", func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		g := c.g
		c.mu.Unlock()
		if g == nil {
			answer(w, nil, errors.New("not signed in"))
			return
		}
		ctx, stop := context.WithTimeout(r.Context(), callTime)
		defer stop()
		l, err := g.ListConversations(ctx, &gmproto.ListConversationsRequest{Count: 50, Folder: gmproto.ListConversationsRequest_INBOX})
		out := []map[string]string{}
		for _, v := range l.GetConversations() {
			if !v.GetIsGroupChat() {
				out = append(out, map[string]string{"id": v.GetConversationID(), "name": v.GetName()})
			}
		}
		answer(w, out, err)
	})
	m.HandleFunc("GET /api/file/{id}/{n}", func(w http.ResponseWriter, r *http.Request) { file(c, w, r) })

	post := func(path string, size int64, f func(context.Context, *http.Request) error) {
		m.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			// Another site cannot set this header, so it cannot send a text through an open page.
			if r.Header.Get("X-Chat-Test") == "" {
				http.Error(w, "missing X-Chat-Test", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, size)
			ctx, stop := context.WithTimeout(r.Context(), callTime)
			defer stop()
			answer(w, true, f(ctx, r))
		})
	}
	post("/api/login", 1<<20, func(_ context.Context, r *http.Request) error {
		var b struct {
			Cookies map[string]string
			Token   string
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			return err
		}
		return c.login(b.Cookies, b.Token)
	})
	type body struct{ ID, Text, Emoji string }
	call := func(path string, f func(context.Context, body) error) {
		post(path, 1<<20, func(ctx context.Context, r *http.Request) error {
			var b body
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
				return err
			}
			return f(ctx, b)
		})
	}
	call("/api/pick", func(ctx context.Context, b body) error { return c.pick(ctx, b.ID) })
	call("/api/older", func(ctx context.Context, _ body) error { return c.older(ctx) })
	call("/api/read", func(ctx context.Context, _ body) error { return c.read(ctx) })
	call("/api/react", func(ctx context.Context, b body) error { return c.react(ctx, b.ID, b.Emoji) })
	call("/api/signout", func(ctx context.Context, _ body) error { return c.signOut(ctx) })
	call("/api/here", func(ctx context.Context, _ body) error {
		g, _, err := c.chosen()
		if err != nil {
			return err
		}
		return g.SetActiveSession(ctx)
	})
	call("/api/send", func(ctx context.Context, b body) error {
		if strings.TrimSpace(b.Text) == "" {
			return errors.New("nothing to send")
		}
		return c.send(ctx, &gmproto.MessageInfo{Data: &gmproto.MessageInfo_MessageContent{MessageContent: &gmproto.MessageContent{Content: b.Text}}})
	})
	post("/api/photo", maxPhoto, func(ctx context.Context, r *http.Request) error {
		g, _, err := c.chosen()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			return err
		}
		kind := http.DetectContentType(data)
		if !strings.HasPrefix(kind, "image/") {
			return errors.New("that is not a photo")
		}
		f, err := g.UploadMedia(ctx, data, "photo."+strings.TrimPrefix(kind, "image/"), kind)
		if err != nil {
			return err
		}
		return c.send(ctx, &gmproto.MessageInfo{Data: &gmproto.MessageInfo_MediaContent{MediaContent: f}})
	})
	return m
}

func answer(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		v = map[string]string{"error": err.Error()}
	}
	_ = json.NewEncoder(w).Encode(v)
}

func file(c *chat, w http.ResponseWriter, r *http.Request) {
	g, _, err := c.chosen()
	if err != nil {
		answer(w, nil, err)
		return
	}
	n, _ := strconv.Atoi(r.PathValue("n"))
	c.mu.Lock()
	infos := c.msgs[r.PathValue("id")].GetMessageInfo()
	c.mu.Unlock()
	if n < 0 || n >= len(infos) || infos[n].GetMediaContent() == nil {
		http.NotFound(w, r)
		return
	}
	f := infos[n].GetMediaContent()
	id, key := f.GetMediaID(), f.GetDecryptionKey()
	if id == "" {
		id, key = f.GetThumbnailMediaID(), f.GetThumbnailDecryptionKey()
	}
	// Someone else sent this file: never let the browser run it as a page.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("Content-Type", "application/octet-stream")
	if t := f.GetMimeType(); strings.HasPrefix(t, "image/") && t != "image/svg+xml" || strings.HasPrefix(t, "video/") || strings.HasPrefix(t, "audio/") {
		w.Header().Set("Content-Type", t)
	}
	if id == "" {
		_, _ = w.Write(f.GetMediaData())
		return
	}
	b, _, err := g.DownloadMedia(r.Context(), id, key)
	if err != nil {
		w.Header().Del("Cache-Control")
		answer(w, nil, err)
		return
	}
	defer b.Close()
	_, _ = io.Copy(w, b)
}
