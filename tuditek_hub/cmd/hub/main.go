// Command hub serves the sync API. Port from HUB_PORT (default 8097), token from HUB_TOKEN or /data/options.json.
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tudy/tuditek-hub/boards/imported"
	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/auth"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/crypt"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/ha"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/importer"
	"github.com/tudy/tuditek-hub/core/people"
	"github.com/tudy/tuditek-hub/core/replay"
	"github.com/tudy/tuditek-hub/core/search"
	"github.com/tudy/tuditek-hub/core/shadow"
	"github.com/tudy/tuditek-hub/core/shadow/diff"
	"github.com/tudy/tuditek-hub/core/sources"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/core/sweep"
	"github.com/tudy/tuditek-hub/core/sync"
	webview "github.com/tudy/tuditek-hub/core/web"
	"github.com/tudy/tuditek-hub/modules/boards"
	"github.com/tudy/tuditek-hub/modules/home"
	"github.com/tudy/tuditek-hub/modules/home/prev"
	"github.com/tudy/tuditek-hub/modules/inbox"
	"github.com/tudy/tuditek-hub/modules/mode"
	"github.com/tudy/tuditek-hub/modules/moderules"
	"github.com/tudy/tuditek-hub/modules/routines"
	"github.com/tudy/tuditek-hub/modules/share"
	"github.com/tudy/tuditek-hub/modules/tasks"
	"github.com/tudy/tuditek-hub/modules/things"
	"github.com/tudy/tuditek-hub/modules/triggers"
	"github.com/tudy/tuditek-hub/modules/tv"
	"github.com/tudy/tuditek-hub/modules/workouts"
)

const (
	keepDays  = 365 // inbox messages kept this long
	sweepHour = 5   // the daily sweep runs at 05:00 local time
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// cfg is everything the hub needs to start. Tests fill it in directly.
type cfg struct {
	Token, HAURL, HAToken, HAAPI string // HAToken empty: no Home Assistant actions, and no mirror
	HAWS                         string // the Home Assistant websocket the mirror reads
	DB, Devices, People, Backup  string // the data file (its folder is the data folder), devices, people, backup folder
	Key                          string // the sealing key; must sit outside the data folder
	ShadowPort                   string // empty: no shadow hub
	PairHosts                    string // hub addresses for the pairing QR, home first then the Tailscale name (QR1)
}

// hub is the running wiring: the live hub, and the shadow hub when SHADOW_PORT is set.
type hub struct {
	c             cfg
	handler       http.Handler
	shadowHandler http.Handler
	live          *store.Store
	devices       *auth.Devices
	people        *people.Directory
	fd            *feed.Feed
	key           []byte
	shadow        *shadow.Copy
	mirror        *mirror.Mirror   // nil without a Home Assistant token
	rec           *replay.Recorder // the house recording; nil without a Home Assistant token
	bg            *background      // the goroutines newHub started; Close stops them
}

// newHub wires the hub. ctx bounds the goroutines it starts; main passes one that lives for the process.
func newHub(parent context.Context, c cfg) (*hub, error) {
	devices, err := auth.Open(c.Devices) // one revocable key per device
	if err != nil {
		return nil, err
	}
	dir, err := people.Open(c.People) // device key -> person, for per-person sync
	if err != nil {
		return nil, err
	}
	key := loadKey(c.Key, filepath.Dir(c.DB))
	s, err := store.OpenStore(c.DB)
	if err != nil {
		return nil, err
	}
	reg := actions.NewRegistry() // modules register their kinds here
	if c.HAToken != "" {
		ha.Register(reg, ha.New(c.HAAPI, c.HAToken))
	}
	var m *mirror.Mirror
	if c.HAToken != "" {
		m = mirror.New(c.HAWS, c.HAToken)
	}
	ctx, cancel := context.WithCancel(parent)
	h := &hub{c: c, live: s, devices: devices, people: dir, key: key, mirror: m, bg: &background{ctx: ctx, cancel: cancel}}
	if m != nil {
		h.rec = replay.New(filepath.Join(filepath.Dir(c.DB), "replay"), m.TimeZone, home.Recorded)
		m.Subscribe(h.rec.Line)
	}
	th := things.New(s, filesFolder(c))                     // OW2: the live store on both ports, so the shadow gets the same one
	treg, tmux := actions.NewRegistry(), http.NewServeMux() // OW4: a card's buttons act on the live store on both ports
	th.Register(treg)
	actions.Routes(tmux, s, treg).Caller = keyName(devices)
	tacts := sync.Routes(tmux, s, c.Token, c.HAURL, devices, dir)
	h.handler, h.fd = wire(h.bg, onPort(c, env("HUB_PORT", "8097")), s, th, tacts, reg, reg, devices, dir, m, key, nil)
	feeds := []*feed.Feed{h.fd}
	if c.ShadowPort != "" {
		// The shadow keeps its copy in memory, so no plain copy of the data is written to disk.
		ss, err := store.OpenStore(":memory:")
		if err != nil {
			h.Close()
			return nil, err
		}
		sreg := actions.NewRegistry()
		if c.HAToken != "" {
			ha.Register(sreg, ha.New(c.HAAPI, c.HAToken))
		}
		// The release card: the candidate rules (modules/home) beside the rules that ship (modules/home/prev), on the
		// same house events (see core/shadow/diff). Its GET /v1/shadow/diff sits behind the same key check as /v1.
		dl := diff.NewLog()
		zone := func() *time.Location {
			if m != nil {
				return m.TimeZone()
			}
			return time.Local
		}
		sh, sfd := wire(h.bg, onPort(c, c.ShadowPort), ss, th, tacts, sreg, sreg.Shadow(), devices, dir, m, key, func(mux *http.ServeMux) { diff.Routes(mux, dl, zone) })
		feeds = append(feeds, sfd)
		h.shadow = shadow.New(s, ss)
		h.shadowHandler = sh
		if m != nil {
			diff.Watch(m, liveAlerts, houseAlerts, dl, sfd)
		}
	}
	h.bg.wait.Add(1) // OW4: the morning reminders, once for both ports
	go func() {
		defer h.bg.wait.Done()
		th.Remind(h.bg.ctx, func() *time.Location {
			if m != nil {
				return m.TimeZone()
			}
			return time.Local
		}, feeds...)
	}()
	return h, nil
}

// houseAlerts is the ids of the candidate house alerts for the release card (contract/home rule 2).
func houseAlerts(ents []mirror.Entity, local string) []string {
	items := home.HouseRules(home.TakeSnapshot(ents), local)
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return ids
}

// liveAlerts is the ids of the alerts the rules that ship (modules/home/prev, frozen at the last release) show.
func liveAlerts(ents []mirror.Entity, local string) []string {
	items := prev.HouseRules(prev.TakeSnapshot(ents), local)
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return ids
}

// wire mounts every module on one mux. reg gets the modules' kinds; act is what serves actions (the shadow's
// Shadow registry on the shadow hub, so its actions are only logged). extra, if set, mounts more routes behind the same guard.
// onPort gives each pair host without a port this hub's port, so one pair_hosts option serves the live hub and the shadow.
func onPort(c cfg, port string) cfg {
	hosts := strings.Fields(c.PairHosts)
	for i, h := range hosts {
		if u, err := url.Parse(h); err == nil && u.Host != "" && u.Port() == "" {
			hosts[i] = strings.TrimSuffix(h, "/") + ":" + port
		}
	}
	c.PairHosts = strings.Join(hosts, " ")
	return c
}

func wire(bg *background, c cfg, s *store.Store, th *things.Module, thingActs http.Handler, reg, act *actions.Registry, devices *auth.Devices, dir *people.Directory, m *mirror.Mirror, key []byte, extra func(*http.ServeMux)) (http.Handler, *feed.Feed) {
	mux := http.NewServeMux()
	door := actions.Routes(mux, s, act)
	door.Caller = keyName(devices) // HB21: a device key may only act as its own device
	cardReg := cards.NewRegistry() // modules register their card sources here
	fd := feed.New(s, cardReg)
	tasks.Register(reg, s)
	mode.Register(reg, s, fd)
	feed.RegisterNotify(reg, fd)
	bg.stops = append(bg.stops, moderules.Watch(s, door, fd)) // runs each mode's actions once when the mode changes
	moderules.Routes(mux, s)
	triggers.Routes(mux, s, door, fd)
	house := houseSource(m)
	home.Routes(mux, house)
	var haCall home.Caller // BCX12h: nil without a Home Assistant token
	if c.HAToken != "" {
		haCall = ha.New(c.HAAPI, c.HAToken)
	}
	home.Register(reg, haCall) // the open action on house alert cards, and the device-sheet extras
	home.Watch(house, fd)      // house alerts into the feed (HM2)
	cardReg.Register(mode.Source(s))
	cardReg.Register(routines.Cards(s))
	feed.Routes(mux, fd)
	sweep.Routes(mux, c.Backup) // BK1: GET /v1/health
	bg.wait.Add(1)              // BK1b: missing-sweep check at start and every hour
	go func() {
		defer bg.wait.Done()
		sweep.Watch(bg.ctx, fd, c.Backup)
	}()
	mode.Routes(mux, s)
	routines.Routes(mux, s, house)                               // UX3c: skipToday and the builder's pickers read the mirror
	workouts.Routes(mux, s)                                      // WK1: a run's workout; its tables are checked on /v1/changes
	tv.Routes(mux, s, house, func(r *http.Request) sync.Viewer { // the routine board on the TV; sees what a search by the same device sees
		v := searchWho(devices, dir)(r)
		return sync.Viewer{Person: v.Viewer, Sole: v.Sole, Household: v.All}
	})
	if m != nil {
		m.Subscribe(routines.NewTriggers(s, door, fd, m.TimeZone).Line) // UX3b: get home, leave, sunset and device changes start routines
	}
	boards.Routes(mux, s, devices, dir, fd) // stage 2b boards calls and refresh runs, behind the device-key door
	// SR1 one search box, behind the device-key door
	search.Routes(mux, search.New(s, fd, append(search.CoreSources(), boards.SearchSource(), inbox.SearchSource(key), th.SearchSource())...), searchWho(devices, dir))
	src := sources.New(s, fd) // PC cards and desk actions (PM0)
	src.Caller = keyName(devices)
	src.Register(reg, cardReg)
	src.Routes(mux)
	inbox.Routes(mux, s, fd, inboxWho(devices, dir), inbox.Settings{KeepDays: keepDays}, key)
	share.Routes(mux, s, shareWho(devices, dir), filesFolder(c), boards.ShareRowAdder(s)) // SH1 share-in; files a board row
	things.Routes(mux, th, thingsWho(devices, dir))
	if extra != nil {
		extra(mux) // before sync.Routes guards the mux
	}
	auth.Routes(mux, devices, c.Token) // enrol and revoke devices; the setup token is the owner's
	pair := auth.NewPairing(devices, dir, strings.Fields(c.PairHosts))
	pair.Routes(mux) // QR1, BCX6h: codes say whose device they make; the claim itself is answered before the guard
	guarded := th.Door(thingsWho(devices, dir), thingActs, sync.Routes(mux, s, c.Token, c.HAURL, devices, dir))
	h := webview.Wrap(tv.Open(pair.Wrap(tasks.Watch(guarded, s, door)))) // the page is public; the data is not
	return h, fd
}

// filesFolder is where uploads are kept: shares and things share it, each file once.
func filesFolder(c cfg) string { return filepath.Join(filepath.Dir(c.DB), "files") }

// houseSource is the house GET /v1/home draws: the Home Assistant mirror, or with no token an empty one that stays stale.
func houseSource(m *mirror.Mirror) home.Source {
	if m != nil {
		return m
	}
	return mirror.New("", "")
}

// keyName says which device a live device key was enrolled as (HB21); the shared token has none.
func keyName(devices *auth.Devices) func(*http.Request) (string, bool) {
	return func(r *http.Request) (string, bool) { return devices.Name(auth.Bearer(r)) }
}

// thingsWho says who asks for things: a device key and its person, else the owner (the setup token or a Home Assistant sign-in).
func thingsWho(devices *auth.Devices, dir *people.Directory) things.Who {
	return func(r *http.Request) things.Caller {
		c := things.Caller{Key: "setup", People: len(dir.List())}
		if id, ok := devices.Who(auth.Bearer(r)); ok {
			p, _ := dir.ByDevice(id)
			c.Key, c.Person = "device", p.ID
			if devices.ReadOnly(auth.Bearer(r)) {
				c.Key = "readonly"
			}
		}
		return c
	}
}

// searchWho says who searches: the person behind a live device key, else the household (sees every item, as sync does).
// A device that may not open Things is a House one to search: it finds all but things (contract/search rule 4).
func searchWho(devices *auth.Devices, dir *people.Directory) func(*http.Request) search.Viewer {
	return func(r *http.Request) search.Viewer {
		c := thingsWho(devices, dir)(r)
		if c.Person != "" { // a key with no person is the owner's own device (SC1)
			return search.Viewer{Viewer: c.Person, Sole: c.People == 1}
		}
		return search.Viewer{All: true, House: !things.MayOpen(c)}
	}
}

// inboxWho says who asked: the person behind a live device key. The shared token has no person, so it is "" (household).
func inboxWho(devices *auth.Devices, dir *people.Directory) inbox.Who {
	return func(r *http.Request) inbox.Caller {
		id, ok := devices.Who(auth.Bearer(r))
		if !ok {
			return inbox.Caller{}
		}
		p, _ := dir.ByDevice(id)
		return inbox.Caller{Person: p.ID, Device: id}
	}
}

// shareWho says who sent a share: the person behind a live device key, else the household (no person).
func shareWho(devices *auth.Devices, dir *people.Directory) share.Who {
	return func(r *http.Request) share.Caller {
		id, ok := devices.Who(auth.Bearer(r))
		if !ok {
			return share.Caller{}
		}
		p, _ := dir.ByDevice(id)
		return share.Caller{Person: p.ID, Device: id, Sole: p.ID != "" && dir.Sole()}
	}
}

// loadKey reads the sealing key. It never stops the hub: with no usable key the backups are written plain.
// The key is never created here; its home (outside the data folder) is set by the add-on.
func loadKey(path, dataDir string) []byte {
	if path == "" {
		log.Printf("no KEY_PATH: backups are not sealed")
		return nil
	}
	k, err := crypt.LoadKey(path, dataDir)
	if err != nil {
		log.Printf("no usable KEY_PATH (%v): backups are not sealed", err)
		return nil
	}
	return k
}

// newKey writes a new sealing key to path and never overwrites one. It returns the exit code.
func newKey(path string) int {
	if _, err := os.Stat(path); err == nil {
		log.Printf("key %s already exists; not overwritten", path)
		return 1
	}
	k, err := crypt.NewKey()
	if err == nil {
		err = crypt.SaveKey(path, k)
	}
	if err != nil {
		log.Printf("new key: %v", err)
		return 1
	}
	return 0
}

// restore puts a backup into an empty data folder (docs/things/RESTORE.md). It returns the exit code.
func restore(backupDir, keyPath, dataDir string) int {
	key, err := crypt.LoadKey(keyPath, dataDir)
	if err != nil {
		log.Printf("restore: key: %v", err)
		return 1
	}
	used, files, err := sweep.Restore(backupDir, dataDir, key)
	if used != "" {
		log.Printf("restored %s and %d files into %s", used, files, dataDir)
	}
	if err != nil {
		log.Printf("restore: %v", err)
		return 1
	}
	return 0
}

// daily is the one timer's job: the backup check, the shadow refresh and the inbox sweep.
func (h *hub) daily() {
	now := time.Now()
	if err := sweep.Sweep(h.fd, h.c.DB, h.c.Backup, h.key, now); err != nil {
		log.Printf("sweep: %v", err)
	}
	if h.rec != nil {
		if n, err := h.rec.Sweep(now); err != nil {
			log.Printf("replay sweep: %v", err)
		} else if n > 0 {
			log.Printf("replay sweep: %d old recording days removed", n)
		}
	}
	if h.shadow != nil {
		if _, err := h.shadow.Refresh(); err != nil {
			log.Printf("shadow refresh: %v", err)
		}
	}
	if err := boards.Sweep(h.live, h.fd, now); err != nil {
		log.Printf("boards sweep: %v", err)
	}
	if n, err := inbox.Sweep(h.live, now.UnixMilli(), keepDays); err != nil {
		log.Printf("inbox sweep: %v", err)
	} else if n > 0 {
		log.Printf("inbox sweep: %d old messages removed", n)
	}
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "-newkey" {
		os.Exit(newKey(os.Args[2])) // run.sh on first start
	}
	if len(os.Args) == 5 && os.Args[1] == "-restore" {
		os.Exit(restore(os.Args[2], os.Args[3], os.Args[4]))
	}
	var opts struct {
		Token     string `json:"token"`
		PairHosts string `json:"pair_hosts"` // add-on option; PAIR_HOSTS wins when set
	}
	opts.Token = os.Getenv("HUB_TOKEN")
	if b, err := os.ReadFile(env("OPTIONS_PATH", "/data/options.json")); err == nil && opts.Token == "" {
		if err := json.Unmarshal(b, &opts); err != nil {
			log.Fatal(err)
		}
	}
	c := cfg{
		Token:      opts.Token,
		HAURL:      env("HA_URL", "http://homeassistant:8123 http://homeassistant"), // inside HA: port 8123, or 80 if moved
		HAToken:    os.Getenv("SUPERVISOR_TOKEN"),                                   // set by Home Assistant inside the add-on
		HAAPI:      env("HA_API", "http://supervisor/core/api"),
		HAWS:       env("HA_WS", "ws://supervisor/core/websocket"),
		DB:         env("DB_PATH", "/data/sync.db"),
		Devices:    env("DEVICES_PATH", "/data/devices.json"),
		People:     env("PEOPLE_PATH", "/data/people.json"),
		Backup:     env("BACKUP_PATH", "/backup"),
		Key:        os.Getenv("KEY_PATH"),
		ShadowPort: os.Getenv("SHADOW_PORT"),
		PairHosts:  env("PAIR_HOSTS", opts.PairHosts),
	}
	h, err := newHub(context.Background(), c)
	if err != nil {
		log.Fatal(err)
	}
	// Once, on an empty hub: copy the old battle-center add-on's changes. A failure is logged and the hub starts anyway.
	if n, err := importer.Run(h.live, env("IMPORT_FROM", ""), env("IMPORT_TOKEN", "")); err != nil {
		log.Printf("import: %v", err)
	} else if n > 0 {
		log.Printf("import: %d changes from the old add-on", n)
	}
	// BD6: the four moved trackers get their board rows once (rule in boards/imported).
	if n, err := imported.Seed(h.live, time.Now()); err != nil {
		log.Printf("boards seed: %v", err)
	} else if n > 0 {
		log.Printf("boards seed: %d moved pages", n)
	}
	if h.shadow != nil {
		if _, err := h.shadow.Refresh(); err != nil {
			log.Printf("shadow refresh: %v", err)
		}
		go func() {
			log.Fatal(http.ListenAndServe(env("HUB_ADDR", "")+":"+c.ShadowPort, h.shadowHandler))
		}()
	}
	if h.mirror != nil {
		go h.mirror.Run(context.Background()) // reconnects on its own; stale until it is back
	}
	if h.rec != nil {
		go h.rec.WatchMode(context.Background(), func() (string, error) {
			m, _, err := mode.Current(h.live)
			return m, err
		}, 2*time.Second)
	}
	go sweep.Daily(context.Background(), sweepHour, h.daily)
	log.Fatal(http.ListenAndServe(env("HUB_ADDR", "")+":"+env("HUB_PORT", "8097"), h.handler))
}
