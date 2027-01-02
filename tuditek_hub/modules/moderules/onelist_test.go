package moderules

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/home"
	"github.com/tudy/tuditek-hub/modules/mode"
)

// VL5 (eco-009, tvha-004, tvha-005): one owner for Good night, Away and Home again, on a made-up house.

// flat is that house: it does what it is told, except what is in deaf, and writes the calls down.
type flat struct {
	mu    sync.Mutex
	ents  map[string]mirror.Entity
	calls []string
	deaf  map[string]bool
	kept  map[string]string // the lights the scene holds
	subs  []func(mirror.Line)
}

func (f *flat) Entities() ([]mirror.Entity, bool, int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []mirror.Entity{}
	for _, e := range f.ents {
		out = append(out, e)
	}
	return out, false, 1
}
func (f *flat) TimeZone() *time.Location       { return time.UTC }
func (f *flat) Subscribe(fn func(mirror.Line)) { f.subs = append(f.subs, fn) }

func (f *flat) set(id, state string) {
	e := f.ents[id]
	e.EntityID, e.State = id, state
	f.ents[id] = e
}

func (f *flat) state(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ents[id].State
}

func (f *flat) CallService(domain, service string, ids []string, data json.RawMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var d struct {
		Option string
		Snap   []string `json:"snapshot_entities"`
	}
	json.Unmarshal(data, &d)
	f.calls = append(f.calls, strings.TrimSpace(domain+"."+service+" "+strings.Join(ids, " ")+" "+d.Option))
	if service == "create" {
		f.kept = map[string]string{}
		for _, id := range d.Snap {
			f.kept[id] = f.ents[id].State
		}
		f.set("scene.hub_before", "unknown")
		return nil
	}
	for _, id := range ids {
		if f.deaf[id] {
			continue
		}
		switch service {
		case "turn_off", "turn_on":
			if id == "scene.hub_before" {
				for l, s := range f.kept {
					f.set(l, s)
				}
			} else if domain != "scene" {
				on := strings.TrimPrefix(service, "turn_")
				f.set(id, on)
				for _, name := range members(f.ents[id]) { // a Hue room does its lamps
					for other, e := range f.ents {
						if e.Attributes["friendly_name"] == name && !f.deaf[other] {
							f.set(other, on)
						}
					}
				}
			} else {
				f.set("light.bedroom_lamp", "on") // the nightlight
			}
		case "select_option":
			f.set(id, d.Option)
		case "press":
			if id == "button.ecobee_clear_hold" {
				f.set("select.ecobee_current_mode", "home")
			}
		case "media_pause":
			f.set(id, "paused")
		case "media_play":
			f.set(id, "playing")
		case "return_to_base":
			f.set(id, "returning")
		}
	}
	return nil
}

func members(e mirror.Entity) (out []string) {
	all, _ := e.Attributes["lights"].([]any)
	for _, x := range all {
		out = append(out, x.(string))
	}
	return out
}

func evening() *flat {
	f := &flat{ents: map[string]mirror.Entity{}, deaf: map[string]bool{}}
	for id, s := range map[string]string{
		"person.someone": "home", "light.living_lamp": "on", "light.kitchen_lamp": "off", "light.paint": "on", "light.bedroom_lamp": "on", "light.gone": "unavailable",
		"scene.bedroom_bedroom_night_time": "unknown", "media_player.living_room_lg_c2_tv": "on", "media_player.living_room_living_room": "playing",
		"fan.master_bedroom": "on", "climate.ecobee": "heat", "select.ecobee_current_mode": "home", "button.ecobee_clear_hold": "unknown",
		"vacuum.living_room_robotuds": "docked", "button.desk_pc_sleep": "unknown", "sensor.desk_pc_last_active": time.Now().Add(-time.Hour).Format(time.RFC3339),
	} {
		f.set(id, s)
	}
	f.ents["light.living_lamp"] = mirror.Entity{EntityID: "light.living_lamp", State: "on", Attributes: map[string]any{"friendly_name": "Living lamp"}}
	f.ents["light.living_room"] = mirror.Entity{EntityID: "light.living_room", State: "on", Attributes: map[string]any{"is_hue_group": true, "lights": []any{"Living lamp"}}}
	return f
}

type hub struct {
	t     *testing.T
	s     *store.Store
	door  *actions.Door
	w     *watcher
	lists *home.Lists
	mux   *http.ServeMux
}

func hubWith(t *testing.T, f *flat) *hub {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	reg, mux := actions.NewRegistry(), http.NewServeMux()
	fd := feed.New(s, cards.NewRegistry())
	mode.Register(reg, s, fd)
	lists := home.NewLists(f, f, s)
	lists.Register(reg)
	h := &hub{t: t, s: s, door: actions.Routes(mux, s, reg), lists: lists, mux: mux}
	h.w = &watcher{s: s, d: h.door}
	h.w.tick()
	return h
}

func (h *hub) press(device, kind, args string) {
	h.t.Helper()
	at := time.Now()
	status, detail, err := h.door.Run(fmt.Sprintf("%s:%d", device, at.UnixNano()), kind, json.RawMessage(args), at.UnixMilli(), device)
	if err != nil || status != "done" {
		h.t.Fatalf("%s from %s: %s %s %v", args, device, status, detail, err)
	}
	h.w.tick()
}

func (h *hub) card() cards.Card {
	h.t.Helper()
	c := h.lists.Cards(time.Now())
	if len(c) != 1 {
		h.t.Fatalf("cards: %+v", c)
	}
	return c[0]
}

func sorted(x []string) []string { x = slices.Clone(x); slices.Sort(x); return x }

func TestGoodNightIsTheSameFromEveryDevice(t *testing.T) {
	want := []string{
		"button.press button.desk_pc_sleep", "light.turn_off light.living_room light.paint", "media_player.media_pause media_player.living_room_living_room",
		"media_player.turn_off media_player.living_room_lg_c2_tv", "scene.create", "scene.turn_on scene.bedroom_bedroom_night_time",
		"select.select_option select.ecobee_current_mode sleep",
	}
	for _, device := range []string{"phone", "wall", "watch", "tv"} {
		t.Run(device, func(t *testing.T) {
			f := evening()
			h := hubWith(t, f)
			h.press(device, "mode.set", `{"mode":"sleep"}`)
			if got := sorted(f.calls); !reflect.DeepEqual(got, want) {
				t.Fatalf("calls:\n got  %q\n want %q", got, want)
			}
			c := h.card()
			if c.Title != "Good night" || !strings.HasPrefix(c.Body, "From "+device+". Lights off, ") || len(c.Actions) != 1 {
				t.Fatalf("card: %+v", c)
			}
			h.w.tick()
			if len(f.calls) != len(want) {
				t.Fatal("a second look ran it again")
			}
		})
	}
}

func TestUndoPutsTheHouseBackAndRunsNothingOfTheOldMode(t *testing.T) {
	f := evening()
	h := hubWith(t, f)
	before := map[string]string{}
	for _, id := range []string{"light.living_lamp", "light.paint", "light.bedroom_lamp", "light.kitchen_lamp", "media_player.living_room_lg_c2_tv", "media_player.living_room_living_room", "select.ecobee_current_mode"} {
		before[id] = f.state(id)
	}
	h.press("phone", "mode.set", `{"mode":"sleep"}`)
	c := h.card()
	h.press("watch", c.Actions[0].Kind, string(c.Actions[0].Args))
	for id, want := range before {
		if got := f.state(id); got != want {
			t.Errorf("%s is %s after Undo, was %s", id, got, want)
		}
	}
	if m, _, _ := mode.Current(h.s); m != "home" {
		t.Fatalf("mode after Undo: %s", m)
	}
	if c := h.lists.Cards(time.Now()); len(c) != 0 {
		t.Fatalf("the card stays after Undo: %+v", c)
	}
	// The same Undo pressed again finds nothing, and never the change before.
	if status, _, _ := h.door.Run("again", "mode.undo", json.RawMessage(`{}`), time.Now().UnixMilli(), "phone"); status == "done" {
		t.Fatal("an Undo was undone")
	}
}

func TestAnOldCardsUndoDoesNotTouchANewerMode(t *testing.T) {
	h := hubWith(t, evening())
	h.press("phone", "mode.set", `{"mode":"sleep"}`)
	old := h.card().Actions[0]
	h.press("phone", "mode.set", `{"mode":"away"}`)
	if status, _, _ := h.door.Run("old", old.Kind, old.Args, time.Now().UnixMilli(), "phone"); status == "done" {
		t.Fatal("the old card undid the newer mode")
	}
}

func TestWhatIsKeptStaysForEveryDevice(t *testing.T) {
	f := evening()
	h := hubWith(t, f)
	h.press("phone", "mode.set", `{"mode":"sleep","keep":["pc","tv"]}`)
	h.press("phone", "mode.undo", `{}`)
	f.calls = nil
	h.press("wall", "mode.set", `{"mode":"sleep"}`)
	for _, c := range f.calls {
		if strings.HasPrefix(c, "button.press button.desk") || strings.HasPrefix(c, "media_player.") {
			t.Fatalf("kept, and still touched: %s", c)
		}
	}
}

func TestPcInUseStaysOnAndADeafDeviceIsNamed(t *testing.T) {
	t.Parallel()
	f := evening()
	f.set("sensor.desk_pc_last_active", time.Now().Add(-5*time.Minute).Format(time.RFC3339))
	f.deaf["media_player.living_room_lg_c2_tv"] = true
	h := hubWith(t, f)
	h.press("phone", "mode.set", `{"mode":"sleep"}`)
	if slices.Contains(f.calls, "button.press button.desk_pc_sleep") {
		t.Fatal("a PC in use was put to sleep")
	}
	if c := h.card(); !strings.Contains(c.Body, "TV did not answer.") || strings.Contains(c.Body, "TV off") || c.Lane != cards.LaneNow {
		t.Fatalf("card: %+v", c)
	}
}

func TestALampItsRoomMissedIsToldByItself(t *testing.T) {
	t.Parallel()
	f := evening()
	f.deaf["light.living_lamp"] = true // it does not hear its room
	h := hubWith(t, f)
	go func() {
		time.Sleep(time.Second)
		f.mu.Lock()
		delete(f.deaf, "light.living_lamp")
		f.mu.Unlock()
	}()
	h.press("phone", "mode.set", `{"mode":"away"}`)
	if f.state("light.living_lamp") != "off" || !slices.Contains(f.calls, "light.turn_off light.living_lamp") {
		t.Fatalf("calls: %q", f.calls)
	}
}

func TestAwayThenHomeGivesTheHeatBack(t *testing.T) {
	f := evening()
	h := hubWith(t, f)
	h.press(mode.Left, "mode.set", `{"mode":"away"}`)
	if f.state("select.ecobee_current_mode") != "away" || f.state("fan.master_bedroom") != "off" {
		t.Fatalf("away: %q", f.calls)
	}
	if b := h.card().Body; !strings.HasPrefix(b, "You left home. Lights off") {
		t.Fatalf("card: %s", b)
	}
	f.calls = nil
	h.press(mode.Back, "mode.set", `{"mode":"home"}`)
	if want := []string{"button.press button.ecobee_clear_hold"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("home again: %q", f.calls)
	}
	// Home pressed when nothing holds the heat touches nothing: a temperature set by hand stays.
	h.press("phone", "mode.set", `{"mode":"focus"}`)
	f.calls = nil
	h.press("phone", "mode.set", `{"mode":"home"}`)
	if len(f.calls) != 0 {
		t.Fatalf("home without a hold: %q", f.calls)
	}
}

func TestAnEmptyHouseSaysSo(t *testing.T) {
	f := evening()
	for id := range f.ents {
		if d := strings.Split(id, ".")[0]; d == "light" || d == "media_player" || d == "fan" {
			f.set(id, "off")
		}
	}
	f.set("select.ecobee_current_mode", "away")
	h := hubWith(t, f)
	h.press(mode.Left, "mode.set", `{"mode":"away"}`)
	if c := h.card(); len(f.calls) != 0 || c.Body != "You left home. Everything was already off." {
		t.Fatalf("%q %+v", f.calls, c)
	}
}

func TestGoodNightAgainRunsAgainButADoubleTapDoesNot(t *testing.T) {
	f := evening()
	h := hubWith(t, f)
	h.press("phone", "mode.set", `{"mode":"sleep","again":true}`)
	f.set("light.kitchen_lamp", "on")
	f.calls = nil
	h.press("wall", "mode.set", `{"mode":"sleep"}`)
	if len(f.calls) != 0 {
		t.Fatalf("the same mode set again ran %q", f.calls)
	}
	h.press("phone", "mode.set", `{"mode":"sleep","again":true}`)
	if f.state("light.kitchen_lamp") != "off" {
		t.Fatal("Good night pressed again left the lamp on")
	}
}

func TestAListCannotReachALock(t *testing.T) {
	f := evening()
	h := hubWith(t, f)
	args := `{"steps":[{"key":"x","entityId":["lock.door"],"service":"unlock"}]}`
	if status, _, _ := h.door.Run("lock", "home.run", json.RawMessage(args), time.Now().UnixMilli(), "phone"); status != "refused" || len(f.calls) != 0 {
		t.Fatalf("%s %q", status, f.calls)
	}
}

func TestMorningEndsSleepOnce(t *testing.T) {
	f := evening()
	h := hubWith(t, f)
	h.press("phone", "mode.set", `{"mode":"sleep"}`)
	_, at, _ := mode.Current(h.s)
	tick := Morning(h.s, h.door)
	now := time.Now().UnixMilli()
	tick(mirror.Line{Type: "tick", T: now, Local: "06:59"})
	if m, _, _ := mode.Current(h.s); m != "sleep" {
		t.Fatal("it ended before its hour")
	}
	tick(mirror.Line{Type: "tick", T: max(now, at+120_000), Local: "07:00"})
	if r, _ := mode.Now(h.s); r.Mode != "home" || r.By != mode.Morning {
		t.Fatalf("at seven: %+v", r)
	}
	h.w.tick()
	if f.state("select.ecobee_current_mode") != "home" {
		t.Fatal("the heat stays on Sleep")
	}
}

func TestLeavingAndComingBack(t *testing.T) {
	f := evening()
	h := hubWith(t, f)
	home.WatchPresence(f, h.door, h.s)
	now := time.Now().UnixMilli()
	line := func(minute int64, state string) {
		f.mu.Lock()
		f.set("person.someone", state)
		f.mu.Unlock()
		for _, fn := range f.subs {
			fn(mirror.Line{Type: "tick", T: now + (minute-11)*60_000})
		}
	}
	is := func(want string) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if r, _ := mode.Now(h.s); r.Mode == want {
				return
			} else if time.Now().After(end) {
				t.Fatalf("mode %+v, want %s", r, want)
			}
		}
	}
	line(0, "home")
	line(1, "not_home")
	line(5, "not_home")
	is("home")
	line(11, "not_home")
	is("away")
	home.WatchPresence(f, h.door, h.s) // a restart does nothing by itself
	line(12, "home")
	is("home")
	if r, _ := mode.Now(h.s); r.By != mode.Back {
		t.Fatalf("by %q", r.By)
	}
}
