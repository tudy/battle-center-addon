package live

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/store"
	hubsync "github.com/tudy/tuditek-hub/core/sync"
)

const setup = "setup-token"

type rig struct {
	t      *testing.T
	s      *store.Store
	fd     *feed.Feed
	d      *auth.Devices
	dir    *people.Directory
	l      *Live
	h      http.Handler
	mu     sync.Mutex
	nudged []string
	house  string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	r := &rig{t: t}
	var err error
	if r.s, err = store.OpenStore(filepath.Join(dir, "s.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.s.Close() })
	r.d, _ = auth.Open(filepath.Join(dir, "d.json"))
	r.dir, _ = people.Open(filepath.Join(dir, "p.json"))
	reg := cards.NewRegistry()
	r.fd = feed.New(r.s, reg)
	reg.Register(auth.Cards(r.d))
	r.l = New(Config{Store: r.s, Feed: r.fd, Cards: reg, Devices: r.d, People: r.dir, Token: setup,
		Home: func() []byte { r.mu.Lock(); defer r.mu.Unlock(); return []byte(r.house) },
		Notify: func(service string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.nudged = append(r.nudged, service)
			return nil
		}})
	mux := http.NewServeMux()
	Routes(mux, r.l)
	r.h = hubsync.Routes(mux, r.s, setup, "", r.d, r.dir)
	return r
}

func (r *rig) run() {
	ctx, stop := context.WithCancel(context.Background())
	go r.l.Run(ctx)
	r.t.Cleanup(func() { stop(); <-r.l.done })
}

func (r *rig) nudges() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.nudged) }

func (r *rig) device(name, person string) (id, key string) {
	r.t.Helper()
	id, key, err := r.d.Enroll(name)
	if err != nil {
		r.t.Fatal(err)
	}
	if person != "" {
		if err := r.dir.Link(person, id); err != nil {
			r.t.Fatal(err)
		}
	}
	return id, key
}

func (r *rig) call(key, method, path, body string) (int, string) {
	r.t.Helper()
	q := httptest.NewRequest(method, path, strings.NewReader(body))
	q.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, q)
	return w.Code, w.Body.String()
}

// pipe is a response that a test reads while it is written.
type pipe struct {
	*io.PipeWriter
	h    http.Header
	code int
}

func (p *pipe) Header() http.Header { return p.h }
func (p *pipe) WriteHeader(c int)   { p.code = c }
func (p *pipe) Flush()              {}

type event struct {
	at   time.Time
	name string
	data map[string]any
}

// hold opens a line and returns its events.
func (r *rig) hold(key, as string) (<-chan event, func()) {
	pr, pw := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	q := httptest.NewRequest("GET", "/v1/live?as="+as, nil).WithContext(ctx)
	q.Header.Set("Authorization", "Bearer "+key)
	out := make(chan event, 100)
	go func() { r.h.ServeHTTP(&pipe{PipeWriter: pw, h: http.Header{}}, q); pw.Close() }()
	go func() {
		defer close(out)
		sc := bufio.NewScanner(pr)
		e := event{}
		for sc.Scan() {
			if name, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				e = event{at: time.Now(), name: name}
			} else if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				_ = json.Unmarshal([]byte(data), &e.data)
				out <- e
			}
		}
	}()
	r.t.Cleanup(func() { stop(); pr.Close() })
	return out, func() { stop(); pr.Close() }
}

// next is the next event that is no beat.
func next(t *testing.T, ch <-chan event) event {
	t.Helper()
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return event{name: "closed"}
			}
			if e.name != "beat" {
				return e
			}
		case <-time.After(3 * time.Second):
			return event{name: "nothing"}
		}
	}
}

func row(table, id, owner string) store.Change {
	return store.Change{Table: table, ID: id, UpdatedAt: time.Now().UnixMilli(), DeviceID: "x", Data: json.RawMessage(fmt.Sprintf(`{"id":%q,"title":"secret words","owner":%q}`, id, owner))}
}

func TestLineTellsAtOnceAndNothingElse(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.run()
	p, _ := r.dir.Enroll("Owner", "")
	_, key := r.device("s25", p.ID)
	_, wall := r.device("wall", "")
	mine, _ := r.hold(key, "phone")
	house, _ := r.hold(wall, "tablet")
	if e := next(t, mine); e.name != "hello" || e.data["hub"] != r.s.ID() || e.data["seq"] != 0.0 || e.data["now"] == 0.0 {
		t.Fatalf("hello: %v", e)
	}
	next(t, house)
	for e := next(t, mine); e.name != "nothing"; e = next(t, mine) { // the made-up cards, looked at for the first time
		if fmt.Sprint(e.data["what"]) != "[cards]" && fmt.Sprint(e.data["what"]) != "[home]" {
			break
		}
	}
	for len(house) > 0 {
		<-house
	}
	at := time.Now()
	seq, err := r.s.Add([]store.Change{row("tasks", "t1", p.ID)})
	if err != nil {
		t.Fatal(err)
	}
	e := next(t, mine)
	if e.name != "changed" || fmt.Sprint(e.data["what"]) != "[tasks tv]" || e.data["seq"] != float64(seq) || len(e.data) != 2 {
		t.Errorf("changed: %v", e)
	}
	if d := e.at.Sub(at); d > time.Second {
		t.Errorf("told after %v", d)
	}
	// Messages are for a person's device alone.
	for e := next(t, house); fmt.Sprint(e.data["what"]) != "[tasks tv]"; e = next(t, house) { // it heard the same, after the made-up cards
		if e.name == "nothing" {
			t.Fatal("the wall did not hear of the task")
		}
	}
	_, _ = r.s.Add([]store.Change{row("inbox_messages", "m1", "")})
	if e := next(t, mine); fmt.Sprint(e.data["what"]) != "[inbox]" {
		t.Errorf("inbox: %v", e)
	}
	if e := next(t, house); e.name != "nothing" {
		t.Errorf("the wall heard of a message: %v", e)
	}
}

func TestLineLocks(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.run()
	p, _ := r.dir.Enroll("Owner", "")
	id, key := r.device("s25", p.ID)
	if code, _ := r.call("nobody", "GET", "/v1/live?as=phone", ""); code != 401 {
		t.Errorf("no key: %d", code)
	}
	if code, _ := r.call(key, "GET", "/v1/live?as=fridge", ""); code != 422 {
		t.Errorf("as: %d", code)
	}
	_, panel, _ := r.d.EnrollReadOnly("panel")
	for path, want := range map[string]int{"PUT /v1/live/push": 403, "GET /v1/live/alerts": 403, "POST /v1/live/used": 403} {
		m, u, _ := strings.Cut(path, " ")
		if code, _ := r.call(panel, m, u, "{}"); code != want {
			t.Errorf("%s with a read-only key: %d", path, code)
		}
	}
	if code, _ := r.call(setup, "GET", "/v1/live/alerts", ""); code != 403 {
		t.Errorf("alerts are a device's: %d", code)
	}
	shown, _ := r.hold(panel, "browser")
	if e := next(t, shown); e.name != "hello" {
		t.Errorf("a read-only display may hold a line: %v", e)
	}

	for name, change := range map[string]func() error{
		"removed":              func() error { return r.d.Revoke(id) },
		"linked to another":    func() error { q, _ := r.dir.Enroll("Ash", ""); return r.dir.Link(q.ID, id) },
		"the token turned off": func() error { return r.d.SetSharedToken(false) },
	} {
		k := key
		if name == "the token turned off" {
			k = setup
		}
		if name == "removed" {
			defer r.d.Restore(id)
		}
		line, _ := r.hold(k, "phone")
		if e := next(t, line); e.name != "hello" {
			t.Fatalf("%s: %v", name, e)
		}
		at := time.Now()
		if err := change(); err != nil {
			t.Fatal(err)
		}
		e := next(t, line)
		for e.name == "changed" {
			e = next(t, line)
		}
		if e.name != "bye" || e.data["why"] != "key" || e.at.Sub(at) > 1500*time.Millisecond {
			t.Errorf("%s: %v after %v", name, e, e.at.Sub(at))
		}
		if e := next(t, line); e.name != "closed" {
			t.Errorf("%s: still open: %v", name, e)
		}
		_ = r.d.Restore(id)
		_ = r.dir.Link(p.ID, id)
	}
}

func TestLinesMakeRoom(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.run()
	_, key := r.device("pc", "")
	first, _ := r.hold(key, "pc")
	next(t, first)
	for range 4 {
		more, _ := r.hold(key, "pc")
		next(t, more)
	}
	e := next(t, first)
	for e.name == "changed" {
		e = next(t, first)
	}
	if e.name != "bye" || e.data["why"] != "more" {
		t.Errorf("the fifth line closes the oldest: %v", e)
	}
	for i := range 12 {
		_, k := r.device(fmt.Sprintf("d%d", i), "")
		for range 4 {
			ch, _ := r.hold(k, "browser")
			if e := next(t, ch); e.name != "hello" {
				t.Fatal(e)
			}
		}
	}
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	if len(r.l.lines) != linesInAll {
		t.Errorf("%d lines, at most %d", len(r.l.lines), linesInAll)
	}
}

// The cases of rule 2, and the beat of rule 3, on a clock of their own.
func TestBundleCases(t *testing.T) {
	type message struct {
		At   int      `json:"at"`
		What []string `json:"what"`
		Seq  int64    `json:"seq"`
	}
	for _, c := range read[struct {
		Name            string
		Commits, Expect []message
	}](t, "bundle") {
		t.Run(c.Name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRig(t) // Run does not run: only what the case says is told
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				q := httptest.NewRequest("GET", "/v1/live?as=phone", nil).WithContext(ctx)
				q.Header.Set("Authorization", "Bearer "+setup)
				w := &recorder{}
				go r.h.ServeHTTP(w, q)
				synctest.Wait()
				w.take()
				start := time.Now()
				for _, m := range c.Commits {
					// A hair early: a change in the very moment a message goes is in it.
					time.Sleep(time.Until(start.Add(time.Duration(m.At)*time.Millisecond - time.Microsecond)))
					cs := []change{}
					for _, x := range m.What {
						cs = append(cs, change{What: x})
					}
					r.l.mu.Lock()
					r.l.seq = m.Seq
					r.l.tell(cs)
					r.l.mu.Unlock()
					synctest.Wait()
				}
				time.Sleep(time.Second)
				synctest.Wait()
				got := []message{}
				for _, e := range w.take() {
					m := message{At: int(e.at.Sub(start).Round(time.Millisecond).Milliseconds())}
					_ = json.Unmarshal([]byte(e.data), &m)
					got = append(got, m)
				}
				if !reflect.DeepEqual(got, c.Expect) {
					t.Errorf("%v, want %v", got, c.Expect)
				}
				time.Sleep(41 * time.Second)
				synctest.Wait()
				if beats := w.take(); len(beats) != 2 || !strings.Contains(beats[0].data, `"now"`) {
					t.Errorf("a beat every 20 s: %v", beats)
				}
				stop()
				synctest.Wait()
			})
		})
	}
}

type written struct {
	at   time.Time
	data string
}

// recorder notes when each event was written.
type recorder struct {
	mu  sync.Mutex
	out []written
}

// take is what was written since the last take.
func (r *recorder) take() []written {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.out
	r.out = nil
	return out
}

func (r *recorder) Header() http.Header { return http.Header{} }
func (r *recorder) WriteHeader(int)     {}
func (r *recorder) Flush()              {}
func (r *recorder) Write(b []byte) (int, error) {
	_, data, _ := strings.Cut(string(b), "data: ")
	r.mu.Lock()
	defer r.mu.Unlock()
	r.out = append(r.out, written{time.Now(), strings.TrimSpace(data)})
	return len(b), nil
}

func TestHomeIsToldWhenItLooksDifferent(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.run()
	line, _ := r.hold(setup, "tv")
	for e := next(t, line); e.name != "nothing"; e = next(t, line) {
	}
	r.l.HomeChanged()
	if e := next(t, line); e.name != "nothing" {
		t.Errorf("nothing looks different: %v", e)
	}
	r.mu.Lock()
	r.house = "a lamp is on"
	r.mu.Unlock()
	r.l.HomeChanged()
	if e := next(t, line); fmt.Sprint(e.data["what"]) != "[home]" {
		t.Errorf("home: %v", e)
	}
}

// until waits for ok, a little at a time.
func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

// A closed phone, from its first registration to the ring.
func TestClosedPhone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.run()
	p, _ := r.dir.Enroll("Owner", "")
	id, key := r.device("s25", p.ID)
	_, pc := r.device("pc", p.ID)
	old := cards.Card{ID: "home:old", Kind: cards.KindMessage, Lane: cards.LaneNow, Title: "Old news"}
	if err := r.fd.Post(old); err != nil {
		t.Fatal(err)
	}
	if code, _ := r.call(key, "PUT", "/v1/live/push", `{"as":"phone","service":"persistent_notification"}`); code != 422 {
		t.Errorf("another service: %d", code)
	}
	if code, body := r.call(key, "PUT", "/v1/live/push", `{"as":"phone","service":"mobile_app_s25"}`); code != 202 {
		t.Fatalf("push: %d %s", code, body)
	}
	until(t, "the push line is tried once", func() bool { return r.nudges() == 1 })
	says := func(want string) {
		t.Helper()
		if _, body := r.call(key, "GET", "/v1/live/push", ""); !strings.Contains(body, want) {
			t.Errorf("push says %s, want %s", body, want)
		}
	}
	says(`"proven":false`)
	if _, body := r.call(key, "GET", "/v1/live/alerts", ""); strings.Contains(body, "home:old") {
		t.Errorf("what stood already rings: %s", body)
	}
	says(`"proven":false`)
	r.call(key, "GET", "/v1/live/alerts?nudged=1", "")
	says(`"proven":true`)
	until(t, "the hub has looked", func() bool { r.l.mu.Lock(); defer r.l.mu.Unlock(); return r.l.st.Started })

	at := time.Now()
	if err := r.fd.Post(cards.Card{ID: "home:washer", Kind: cards.KindMessage, Lane: cards.LaneNow, Title: "Washer done"}); err != nil {
		t.Fatal(err)
	}
	until(t, "the phone is nudged", func() bool { return r.nudges() == 2 })
	if d := time.Since(at); d > 2*time.Second {
		t.Errorf("nudged after %v", d)
	}
	var got struct {
		Alerts []struct {
			ID   string
			On   []string
			Card cards.Card
		}
	}
	_, body := r.call(key, "GET", "/v1/live/alerts?nudged=1", "")
	if err := json.Unmarshal([]byte(body), &got); err != nil || len(got.Alerts) != 1 || got.Alerts[0].Card.Title != "Washer done" || fmt.Sprint(got.Alerts[0].On) != "[phone]" {
		t.Fatalf("alerts: %s", body)
	}
	take := "/v1/live/alerts/" + got.Alerts[0].ID + "/take"
	if code, _ := r.call(pc, "POST", take, ""); code != 409 {
		t.Errorf("somebody else takes it: %d", code)
	}
	for range 2 {
		if code, body := r.call(key, "POST", take, ""); code != 200 || strings.TrimSpace(body) != "{}" {
			t.Errorf("take: %d %s", code, body)
		}
	}
	if _, body := r.call(key, "GET", "/v1/live/alerts", ""); strings.Contains(body, "washer") {
		t.Errorf("it rings once: %s", body)
	}

	// A restart rings nothing again.
	again := New(r.l.c)
	if _, ok := again.st.Rung[got.Alerts[0].ID]; !ok || !again.st.Devices[id].Proven || !again.st.Started {
		t.Error("what rang is forgotten after a restart")
	}
	// The same push line proven by another device is that one's.
	_, newer := r.device("s26", p.ID)
	r.call(newer, "PUT", "/v1/live/push", `{"as":"phone","service":"mobile_app_s25"}`)
	r.call(newer, "GET", "/v1/live/alerts?nudged=1", "")
	says(`"service":""`)
	if code, _ := r.call(newer, "DELETE", "/v1/live/push", ""); code != 204 {
		t.Errorf("push gone: %d", code)
	}
}

// A ring with its own odd characters goes through the address.
func TestTakeReadsTheWholeID(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.run()
	p, _ := r.dir.Enroll("Owner", "")
	_, key := r.device("s25", p.ID)
	line, _ := r.hold(key, "phone")
	next(t, line)
	until(t, "first look", func() bool { r.l.mu.Lock(); defer r.l.mu.Unlock(); return r.l.st.Started })
	_ = r.fd.Post(cards.Card{ID: "routine-started:r/1", Kind: cards.KindMessage, Lane: cards.LaneToday, Title: "x", Alert: []string{"watch"}, Ring: "run:2027-01-02"})
	e := next(t, line)
	for e.name == "changed" && !strings.Contains(fmt.Sprint(e.data["what"]), "alerts") {
		e = next(t, line)
	}
	if e.name != "changed" {
		t.Fatalf("an open phone is told by its line: %v", e)
	}
	if code, body := r.call(key, "POST", "/v1/live/alerts/routine-started%3Ar%2F1%23run%3A2027-01-02/take", ""); code != 200 {
		t.Errorf("take: %d %s", code, body)
	}
}
