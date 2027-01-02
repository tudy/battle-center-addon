package sources

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

const (
	savedCards   = "source_cards/" // + device: its last post, kept as a state, not as history
	queueTable   = "pc_queue"      // one row per queued action; status changes are new rows
	offlineAfter = 90 * time.Second
	expireAfter  = 120 * time.Second // rule 2 in contract/pc/README.md
	awayAfter    = 30 * time.Second  // rule 4: a PC asks for its actions every 5 s
	maxCards     = 20
	maxBody      = 64 << 10
)

var (
	deskOnly = []string{"pc.display", "pc.startup"}
	safeKind = []string{"pc.pause", "pc.resume", "pc.torrent.add", "pc.volume"}
	deviceRE = regexp.MustCompile(`^[a-z0-9-]{1,40}$`) // as long as a key's name may be (auth.ValidName)
	magnetRE = regexp.MustCompile(`^magnet:\?xt=urn:btih:[0-9a-zA-Z]{32,40}(&|$)`)
)

// row is one queued PC action, as stored in pc_queue. Args came from outside the hub, so the row is untrusted.
type row struct {
	ID        string          `json:"id"`
	Device    string          `json:"device"`
	Kind      string          `json:"kind"`
	Args      json.RawMessage `json:"args"`
	QueuedAt  int64           `json:"queuedAt"`
	Status    string          `json:"status"` // queued, done, failed, expired
	Detail    string          `json:"detail,omitempty"`
	DoneAt    int64           `json:"doneAt,omitempty"`
	SentAt    int64           `json:"sentAt,omitempty"` // set when pending hands the row out: once only
	Untrusted bool            `json:"untrusted"`
}

// post is a device's last POST.
type post struct {
	Name  string       `json:"name"`
	At    int64        `json:"at"`
	Local string       `json:"local"`
	Cards []cards.Card `json:"cards"`
}

// queue returns nil when the PC action may be queued, else the refusal text the door gives (contract/pc rule 1).
func queue(kind string, args json.RawMessage) error {
	if contains(deskOnly, kind) {
		return errors.New("desk only: not run from a phone")
	}
	if !contains(safeKind, kind) {
		return errors.New("unknown kind")
	}
	var a map[string]any
	if err := json.Unmarshal(args, &a); err != nil {
		return errors.New("args must be an object")
	}
	device, _ := a["device"].(string)
	if !deviceRE.MatchString(device) {
		return errors.New("device is required")
	}
	switch kind {
	case "pc.pause", "pc.resume":
		job, _ := a["job"].(string)
		if job != "render" && job != "torrent" {
			return errors.New("job must be render or torrent")
		}
		if id, _ := a["id"].(string); id == "" {
			return errors.New(`id is required ("*" for all)`)
		}
	case "pc.torrent.add":
		magnet, _ := a["magnet"].(string)
		if len(magnet) > 2048 || !magnetRE.MatchString(magnet) {
			return errors.New("magnet must be a magnet:?xt=urn:btih: link of at most 2048 characters")
		}
	case "pc.volume":
		var set []string
		for _, k := range []string{"percent", "step", "mute"} {
			if _, ok := a[k]; ok {
				set = append(set, k)
			}
		}
		if len(set) != 1 {
			return errors.New("volume takes exactly one of percent, step, mute")
		}
		if v, ok := a["percent"]; ok && !(isInt(v, 0, 100)) {
			return errors.New("percent is 0 to 100")
		}
		if v, ok := a["step"]; ok && !(isInt(v, -100, 100) && v != 0.0) {
			return errors.New("step is -100 to 100, not 0")
		}
		if v, ok := a["mute"]; ok {
			if _, isBool := v.(bool); !isBool {
				return errors.New("mute is true or false")
			}
		}
	}
	return nil
}

// handout is what GET /v1/actions/pending returns for one row.
type handout struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Args     json.RawMessage `json:"args"`
	QueuedAt int64           `json:"queuedAt"`
}

// pendingPick decides, for one device at now, which queued rows are handed out and which expire. Rows already
// handed out (SentAt set) are never handed out again, but still expire on time.
func pendingPick(rows []row, device string, now int64) ([]handout, []string) {
	mine := []row{}
	for _, r := range rows {
		if r.Device == device && r.Status == "queued" {
			mine = append(mine, r)
		}
	}
	sort.SliceStable(mine, func(i, j int) bool { return mine[i].QueuedAt < mine[j].QueuedAt })
	out, expire := []handout{}, []string{}
	for _, r := range mine {
		switch {
		case now-r.QueuedAt > expireAfter.Milliseconds():
			expire = append(expire, r.ID)
		case r.SentAt == 0:
			out = append(out, handout{r.ID, r.Kind, r.Args, r.QueuedAt})
		}
	}
	return out, expire
}

// sourceCards returns the cards the hub serves for one device's last post (contract/pc rule 3).
func sourceCards(device string, p post, now int64) []cards.Card {
	if now-p.At > offlineAfter.Milliseconds() {
		return []cards.Card{{
			ID: "src:" + device + ":offline", Kind: cards.KindMessage, Lane: cards.LaneToday,
			Title: p.Name + " is offline", Body: "Last heard at " + p.Local,
			Items: []cards.Item{}, Actions: []cards.Action{}, Untrusted: false,
		}}
	}
	out := []cards.Card{}
	for _, c := range p.Cards {
		if c.Lane == cards.LaneNow {
			continue // Now is for things that need the owner; a PC cannot put itself there
		}
		c.ID = "src:" + device + ":" + c.ID
		c.Untrusted = true
		out = append(out, c)
	}
	return out
}

// Sources is the PC module: it holds the store, the feed (for failed results) and a clock.
type Sources struct {
	s   *store.Store
	f   *feed.Feed
	now func() time.Time
	// Caller names the device the request's key was enrolled as; nil means no device keys are checked (tests).
	Caller func(*http.Request) (string, bool)
	// Changed, if set, is told when a PC's cards say something new (the live line). It must not block.
	Changed func()

	mu    sync.Mutex
	last  int64            // newest stamp written, so two writes of one row never share a millisecond
	posts map[string]post  // by device; a PC posts every 5 s, so only each new minute is written down (VF14)
	heard map[string]int64 // by device: when it last posted or asked
	open  map[string]*ask  // questions a PC took and has not answered
	asks  chan *ask
	ears  time.Time // when a PC last listened for questions
}

func New(s *store.Store, f *feed.Feed) *Sources {
	m := &Sources{s: s, f: f, now: time.Now, posts: map[string]post{}, heard: map[string]int64{}, open: map[string]*ask{}, asks: make(chan *ask)}
	saved, err := s.States(savedCards)
	if err != nil {
		log.Printf("PC cards: %v", err) // the next post brings them back
	}
	for device, data := range saved {
		var p post
		if json.Unmarshal(data, &p) == nil {
			m.posts[device] = p
		}
	}
	return m
}

// Register adds the four safe PC kinds (queued for the PC) and the two desk-only kinds (refused by the door),
// and the card source that serves every device's cards.
func (m *Sources) Register(reg *actions.Registry, cr *cards.Registry) {
	for _, k := range safeKind {
		kind := k
		reg.Register(kind, "hub", true, func(args json.RawMessage) error {
			if err := queue(kind, args); err != nil {
				return err
			}
			return m.enqueue(kind, args)
		})
	}
	for _, k := range deskOnly {
		kind := k
		reg.Register(kind, "hub", false, func(args json.RawMessage) error { return queue(kind, args) })
	}
	cr.Register(m.CardSource)
}

// CardSource serves sourceCards() for every device that has posted.
func (m *Sources) CardSource(now time.Time) []cards.Card {
	m.mu.Lock()
	posts := maps.Clone(m.posts)
	m.mu.Unlock()
	out := []cards.Card{}
	for _, device := range slices.Sorted(maps.Keys(posts)) {
		for _, card := range sourceCards(device, posts[device], now.UnixMilli()) {
			card.UpdatedAt = posts[device].At
			out = append(out, card)
		}
	}
	return out
}

// Routes registers the PC's POST and GET calls (contract/pc Calls). Register them on the token-guarded mux.
func (m *Sources) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/sources/{device}/cards", m.postCards)
	mux.HandleFunc("GET /v1/actions/pending", m.pending)
	mux.HandleFunc("POST /v1/actions/pending/{id}", m.result)
	mux.HandleFunc("GET /v1/pc/asks", m.listen)
	mux.HandleFunc("POST /v1/pc/asks/{id}", m.answered)
}

// who is the device that asks: the name its key was enrolled as, whatever it calls itself in said (contract/pc rule 4).
// It answers the request itself when there is none. With no Caller set (tests) said is believed.
func (m *Sources) who(w http.ResponseWriter, r *http.Request, said string) (string, bool) {
	if !deviceRE.MatchString(said) {
		http.Error(w, "device is required", 400)
		return "", false
	}
	if m.Caller != nil {
		name, ok := m.Caller(r)
		if !ok {
			http.Error(w, "only a device's own key may do this", 403)
			return "", false
		}
		said = name
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.heard[said] = m.now().UnixMilli()
	return said, true
}

// address makes the buttons of a device's own cards name the device as the hub knows it, so a tap finds its way back.
func address(device string, cs []cards.Card) {
	for _, c := range cs {
		for i, a := range c.Actions {
			var args map[string]any
			if !contains(safeKind, a.Kind) || json.Unmarshal(a.Args, &args) != nil || args == nil {
				continue
			}
			args["device"] = device
			if b, err := json.Marshal(args); err == nil {
				c.Actions[i].Args = b
			}
		}
	}
}

func (m *Sources) postCards(w http.ResponseWriter, r *http.Request) {
	device, ok := m.who(w, r, r.PathValue("device"))
	if !ok {
		return
	}
	var body struct {
		Name  string       `json:"name"`
		Cards []cards.Card `json:"cards"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if body.Name == "" {
		http.Error(w, "name is required", 400)
		return
	}
	if len(body.Cards) > maxCards {
		http.Error(w, "at most 20 cards", 400)
		return
	}
	for i := range body.Cards {
		if err := body.Cards[i].Check(); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	address(device, body.Cards)
	now := m.now()
	p := post{Name: body.Name, At: now.UnixMilli(), Local: now.Format("15:04"), Cards: body.Cards}
	if err := m.keep(device, p); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// keep makes p the device's last post. It is written down once a minute, as often as "Last heard at" can change.
func (m *Sources) keep(device string, p post) error {
	m.mu.Lock()
	old, ok := m.posts[device]
	m.posts[device] = p
	m.mu.Unlock()
	if m.Changed != nil && !reflect.DeepEqual(old.Cards, p.Cards) {
		m.Changed()
	}
	if ok && old.Local == p.Local && p.At-old.At < time.Minute.Milliseconds() {
		return nil
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return m.s.SaveState(savedCards+device, data)
}

func (m *Sources) pending(w http.ResponseWriter, r *http.Request) {
	device, ok := m.who(w, r, r.URL.Query().Get("device"))
	if !ok {
		return
	}
	rows, err := m.queue()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	now := m.now().UnixMilli()
	out, expire := pendingPick(rows, device, now)
	for _, id := range expire {
		if err := m.update(rows, id, func(x *row) { x.Status = "expired" }); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	}
	for _, h := range out {
		if err := m.update(rows, h.ID, func(x *row) { x.SentAt = now }); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (m *Sources) result(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Status string `json:"status"`
		Detail string `json:"detail"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if body.Status != "done" && body.Status != "failed" {
		http.Error(w, `status is "done" or "failed"`, 400)
		return
	}
	rows, err := m.queue()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	var found *row
	for i := range rows {
		if rows[i].ID == id {
			found = &rows[i]
		}
	}
	if found == nil {
		http.Error(w, "no such action", 404)
		return
	}
	device, ok := m.who(w, r, found.Device)
	if !ok {
		return
	}
	if device != found.Device {
		http.Error(w, "device does not match its key", 403)
		return
	}
	if found.Status != "queued" {
		http.Error(w, "already "+found.Status, 409)
		return
	}
	now := m.now().UnixMilli()
	if err := m.update(rows, id, func(x *row) { x.Status, x.Detail, x.DoneAt = body.Status, body.Detail, now }); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if body.Status == "failed" {
		if err := m.f.Post(cards.Card{
			ID: "pc-fail-" + id, Kind: cards.KindMessage, Lane: cards.LaneLog,
			Title: "PC: " + body.Detail, Untrusted: true,
		}); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// Torrent queues a magnet link for the PC that posted last, as a tap on pc.torrent.add does. Its error is for the person.
func (m *Sources) Torrent(magnet string) error {
	m.mu.Lock()
	device, at := "", int64(0)
	for d, p := range m.posts {
		if p.At > at {
			device, at = d, p.At
		}
	}
	m.mu.Unlock()
	if device == "" {
		return errors.New("the PC is not connected")
	}
	args, err := json.Marshal(map[string]string{"device": device, "magnet": magnet})
	if err != nil {
		return err
	}
	if err := queue("pc.torrent.add", args); err != nil {
		return err
	}
	return m.enqueue("pc.torrent.add", args)
}

// enqueue writes a new queued row for a PC action the door has accepted.
func (m *Sources) enqueue(kind string, args json.RawMessage) error {
	var a struct {
		Device string `json:"device"`
	}
	json.Unmarshal(args, &a)
	now := m.now()
	m.mu.Lock()
	last, heard := m.heard[a.Device]
	m.mu.Unlock()
	if !heard || now.UnixMilli()-last > awayAfter.Milliseconds() {
		return errors.New("the PC is not connected")
	}
	r := row{
		ID: fmt.Sprintf("pc-%d", now.UnixNano()), Device: a.Device, Kind: kind, Args: args,
		QueuedAt: now.UnixMilli(), Status: "queued", Untrusted: true,
	}
	return m.put(queueTable, r.ID, r.Device, r)
}

// queue returns the newest row of every PC action.
func (m *Sources) queue() ([]row, error) {
	cs, err := m.s.Latest(queueTable)
	if err != nil {
		return nil, err
	}
	out := []row{}
	for _, c := range cs {
		var r row
		if json.Unmarshal(c.Data, &r) == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// update writes the row with id changed by fn as a new change. rows is the set read just before.
func (m *Sources) update(rows []row, id string, fn func(*row)) error {
	for _, r := range rows {
		if r.ID == id {
			fn(&r)
			return m.put(queueTable, id, r.Device, r)
		}
	}
	return fmt.Errorf("no row %s", id)
}

// put stores one change with a stamp no other write in this process shares.
func (m *Sources) put(tbl, id, device string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = m.s.Add([]store.Change{{Table: tbl, ID: id, UpdatedAt: m.stamp(), DeviceID: device, Data: data}})
	return err
}

func (m *Sources) stamp() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.now().UnixMilli()
	if t <= m.last {
		t = m.last + 1
	}
	m.last = t
	return t
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// isInt: v is a JSON number that is a whole number from lo to hi.
func isInt(v any, lo, hi float64) bool {
	f, ok := v.(float64)
	return ok && f == math.Trunc(f) && f >= lo && f <= hi
}
