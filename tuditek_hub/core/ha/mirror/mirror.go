package mirror

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
	_ "time/tzdata" // the add-on image has no zoneinfo; the hub's time zone must still load

	"github.com/coder/websocket"
)

// Entity is one Home Assistant state, as the mirror keeps it.
type Entity struct {
	EntityID   string         `json:"entity_id"`
	State      string         `json:"state"`
	Attributes map[string]any `json:"attributes"`
}

// Line is one line of the house recording (contract/home, "The recording"). Type is snapshot, state or tick.
type Line struct {
	Type       string
	T          int64    // epoch ms
	Local      string   // HH:MM in the hub's time zone
	States     []Entity // snapshot
	EntityID   string   // state
	State      *string  // state; nil when the entity was removed
	Attributes map[string]any
}

// MarshalJSON writes only the fields the contract lists for each type; a removed state is "state": null.
func (l Line) MarshalJSON() ([]byte, error) {
	out := map[string]any{"type": l.Type, "t": l.T, "local": l.Local}
	switch l.Type {
	case "snapshot":
		out["states"] = l.States
	case "state":
		out["entityId"] = l.EntityID
		out["state"] = l.State
		out["attributes"] = l.Attributes
	}
	return json.Marshal(out)
}

// Mirror keeps Home Assistant's states in memory, fed by its websocket.
type Mirror struct {
	url, token string
	now        func() time.Time
	backoff    func(attempt int) time.Duration
	every      time.Duration // the recording's tick
	pingEvery  time.Duration // how often a silent socket is checked; a missed ping drops the connection

	mu       sync.Mutex
	entities map[string]Entity
	stale    bool // true until the first snapshot, and while disconnected
	at       int64
	tz       *time.Location
	zoned    bool // tz is the home's: Home Assistant said so, now or before a restart
	subs     []func(Line)
}

// New makes a mirror for the websocket url (for example ws://supervisor/core/websocket) with its bearer token.
func New(url, token string) *Mirror {
	return &Mirror{
		url: url, token: token, now: time.Now, backoff: defaultBackoff, every: time.Minute, pingEvery: 30 * time.Second,
		entities: map[string]Entity{}, stale: true, tz: time.UTC,
	}
}

// defaultBackoff waits 1, 2, 4, 8, 16, 32 and then 60 seconds between attempts.
func defaultBackoff(attempt int) time.Duration {
	if attempt > 6 {
		attempt = 6
	}
	d := time.Second << attempt
	if d > time.Minute {
		d = time.Minute
	}
	return d
}

// Subscribe calls f for every line of the recording, from the next line on. f must not block.
func (m *Mirror) Subscribe(f func(Line)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subs = append(m.subs, f)
}

// Entities returns every mirrored state sorted by id, whether the mirror is stale (not connected), and the epoch ms
// of the newest event it holds. The last known states are kept while stale.
func (m *Mirror) Entities() ([]Entity, bool, int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Entity, 0, len(m.entities))
	for _, e := range m.entities {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EntityID < out[j].EntityID })
	return out, m.stale, m.at
}

// SetTimeZone gives the zone Home Assistant named before a restart, so the hub need not wait for it to answer again.
func (m *Mirror) SetTimeZone(name string) error {
	tz, err := time.LoadLocation(name)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tz, m.zoned = tz, true
	return nil
}

// Zoned says whether TimeZone is the home's. Until then nothing that runs at a time of day may start (VF19).
func (m *Mirror) Zoned() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.zoned
}

// TimeZone is Home Assistant's time zone (get_config). It is UTC until Zoned.
func (m *Mirror) TimeZone() *time.Location {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tz
}

// Run connects, mirrors and reconnects until ctx ends. It returns ctx's error.
func (m *Mirror) Run(ctx context.Context) error {
	go m.ticks(ctx)
	attempt := 0
	for {
		if m.session(ctx) {
			attempt = 0
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.backoff(attempt)):
		}
		attempt++
	}
}

// session runs one connection. It reports whether the mirror got as far as a snapshot.
func (m *Mirror) session(ctx context.Context) (up bool) {
	defer m.markStale()
	conn, _, err := websocket.Dial(ctx, m.url, nil)
	if err != nil {
		return false
	}
	defer conn.CloseNow()
	// The default read limit is 32 KB; get_states on a real house is about 257 KB.
	conn.SetReadLimit(maxMessage)
	ka, stopKeepAlive := context.WithCancel(ctx)
	defer stopKeepAlive()
	go m.keepAlive(ka, conn)
	if err := m.handshake(ctx, conn); err != nil {
		return false
	}
	m.mu.Lock()
	m.stale = false
	m.mu.Unlock()
	states, _, _ := m.Entities()
	m.emit(m.stamp(Line{Type: "snapshot", States: states}))
	for {
		in, err := read(ctx, conn)
		if err != nil {
			return true
		}
		if in.Type == "event" && in.Event != nil && in.Event.Data.EntityID != "" {
			m.apply(in.Event.Data.EntityID, in.Event.Data.NewState)
		}
	}
}

// maxMessage caps one websocket message at 8 MB.
const maxMessage = 8 << 20

// keepAlive pings every pingEvery. A ping that gets no answer in that time closes the socket, so the blocked read
// fails and session returns, and Run redials.
func (m *Mirror) keepAlive(ctx context.Context, conn *websocket.Conn) {
	t := time.NewTicker(m.pingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, m.pingEvery)
			err := conn.Ping(pctx)
			cancel()
			if err != nil && ctx.Err() == nil {
				conn.CloseNow()
				return
			}
		}
	}
}

// handshake does auth, get_config, subscribe_events and get_states, in that order. Subscribing before get_states
// means no change is missed between the two; events that arrive before the answer are already in it.
func (m *Mirror) handshake(ctx context.Context, conn *websocket.Conn) error {
	in, err := read(ctx, conn)
	if err != nil {
		return err
	}
	if in.Type != "auth_required" {
		return fmt.Errorf("expected auth_required, got %q", in.Type)
	}
	if err := write(ctx, conn, map[string]any{"type": "auth", "access_token": m.token}); err != nil {
		return err
	}
	if in, err = read(ctx, conn); err != nil {
		return err
	}
	if in.Type != "auth_ok" {
		return errors.New("home assistant did not accept the token") // never print the token
	}
	raw, err := request(ctx, conn, 1, map[string]any{"type": "get_config"})
	if err != nil {
		return err
	}
	var cfg struct {
		TimeZone string `json:"time_zone"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	tz, err := time.LoadLocation(cfg.TimeZone)
	if err != nil {
		tz = m.TimeZone() // shortcut: an unknown time zone keeps the last one or UTC, upgrade when the hub shows a wrong house time
	}
	if _, err := request(ctx, conn, 2, map[string]any{"type": "subscribe_events", "event_type": "state_changed"}); err != nil {
		return err
	}
	raw, err = request(ctx, conn, 3, map[string]any{"type": "get_states"})
	if err != nil {
		return err
	}
	var states []Entity
	if err := json.Unmarshal(raw, &states); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tz, m.zoned = tz, true
	m.entities = make(map[string]Entity, len(states))
	for _, e := range states {
		m.entities[e.EntityID] = e
	}
	m.at = m.now().UnixMilli()
	return nil
}

// apply stores one state_changed event and tells the subscribers. A nil new state means the entity was removed.
func (m *Mirror) apply(id string, e *Entity) {
	m.mu.Lock()
	var state *string
	var attrs map[string]any
	if e == nil {
		delete(m.entities, id)
	} else {
		m.entities[id] = *e
		s := e.State
		state, attrs = &s, e.Attributes
	}
	m.at = m.now().UnixMilli()
	m.mu.Unlock()
	m.emit(m.stamp(Line{Type: "state", EntityID: id, State: state, Attributes: attrs}))
}

// ticks writes a tick line every minute, connected or not, so the recording has a line for every minute. It waits for the
// time zone: a tick starts what is due, and Local would be wrong.
func (m *Mirror) ticks(ctx context.Context) {
	t := time.NewTicker(m.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if m.Zoned() {
				m.emit(m.stamp(Line{Type: "tick"}))
			}
		}
	}
}

func (m *Mirror) markStale() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stale = true
}

// stamp sets the line's time (epoch ms) and local time (HH:MM in the hub's time zone).
func (m *Mirror) stamp(l Line) Line {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.now()
	l.T = t.UnixMilli()
	l.Local = t.In(m.tz).Format("15:04")
	return l
}

// emit hands a line to the subscribers without holding the lock, so a subscriber may call Entities.
func (m *Mirror) emit(l Line) {
	m.mu.Lock()
	subs := append([]func(Line){}, m.subs...)
	m.mu.Unlock()
	for _, f := range subs {
		f(l)
	}
}

// msg is the part of a Home Assistant websocket message the mirror reads.
type msg struct {
	ID      int             `json:"id"`
	Type    string          `json:"type"`
	Success bool            `json:"success"`
	Result  json.RawMessage `json:"result"`
	Event   *struct {
		Data struct {
			EntityID string  `json:"entity_id"`
			NewState *Entity `json:"new_state"`
		} `json:"data"`
	} `json:"event"`
}

func read(ctx context.Context, conn *websocket.Conn) (msg, error) {
	_, b, err := conn.Read(ctx)
	if err != nil {
		return msg{}, err
	}
	var in msg
	err = json.Unmarshal(b, &in)
	return in, err
}

func write(ctx context.Context, conn *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, b)
}

// request sends body with its id and returns the result of that request, skipping events that arrive meanwhile.
func request(ctx context.Context, conn *websocket.Conn, id int, body map[string]any) (json.RawMessage, error) {
	body["id"] = id
	if err := write(ctx, conn, body); err != nil {
		return nil, err
	}
	for {
		in, err := read(ctx, conn)
		if err != nil {
			return nil, err
		}
		if in.Type == "result" && in.ID == id {
			if !in.Success {
				return nil, fmt.Errorf("home assistant refused %v", body["type"])
			}
			return in.Result, nil
		}
	}
}
