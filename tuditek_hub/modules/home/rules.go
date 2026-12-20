// Package home is the house as the hub sees it: the Home Assistant mirror turned into a snapshot, the house rules
// that raise alerts, and the feed cards they post. The rules are contract/home rules 1 to 6; cases.json is their test.
package home

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/ha/mirror"
)

// The entities the rules name (contract/home, "Entities the rules name").
const (
	dyFan     = "fan.master_bedroom"
	dyClim    = "climate.master_bedroom"
	dyNight   = "switch.master_bedroom_night_mode"
	ecobee    = "climate.ecobee"
	tvID      = "media_player.living_room_lg_c2_tv"
	tabBatt   = "sensor.galaxy_tab_battery_level"
	tabState  = "sensor.galaxy_tab_battery_state"
	pm25ID    = "sensor.master_bedroom_pm_2_5"
	filterID  = "sensor.master_bedroom_filter_life"
	weatherID = "weather.home"
)

var roles = []string{dyFan, dyClim, dyNight, ecobee, tvID, tabState, pm25ID, filterID, weatherID}

var roomNames = map[string]string{"living": "living room", "kitchen": "kitchen", "bath": "bathroom", "bed": "bedroom"}

var roomPrefixes = []struct{ prefix, room string }{
	{"living_", "living"}, {"tv_", "living"}, {"kitchen_", "kitchen"}, {"bath_", "bath"}, {"bathroom_", "bath"}, {"bedroom_", "bed"},
}

var plainNumber = regexp.MustCompile(`^-?\d+(\.\d+)?$`)
var batteryWord = regexp.MustCompile(`(?i) ?battery( level)?$`)
var sentenceEnd = regexp.MustCompile(`\.(\s|$)| ·`)

// Snapshot is what the apps draw of the house (contract/home, rule 1).
type Snapshot struct {
	Rooms     []Room    `json:"rooms"`
	Lights    []Light   `json:"lights"`
	Scenes    []Scene   `json:"scenes"`
	Devices   []Device  `json:"devices"`
	Climate   Climate   `json:"climate"`
	Vacuum    *Vacuum   `json:"vacuum"`
	TV        TV        `json:"tv"`
	Batteries []Battery `json:"batteries"`
	Updates   []string  `json:"updates"`
}

type Room struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Lit   int    `json:"lit"`
	Total int    `json:"total"`
}

type Light struct {
	EntityID    string   `json:"entityId"`
	Name        string   `json:"name"`
	Room        *string  `json:"room"`
	On          bool     `json:"on"`
	Brightness  *float64 `json:"brightness"`
	Unavailable bool     `json:"unavailable"`
}

// Scene is one scene.* entity the apps can run (contract/home, rule 1).
type Scene struct {
	EntityID string  `json:"entityId"`
	Name     string  `json:"name"`
	Room     *string `json:"room"`
}

type Device struct {
	EntityID string  `json:"entityId"`
	Name     string  `json:"name"`
	Domain   string  `json:"domain"`
	State    string  `json:"state"`
	Room     *string `json:"room"`
}

type Climate struct {
	Ecobee        Ecobee   `json:"ecobee"`
	Dyson         Dyson    `json:"dyson"`
	PM25          *float64 `json:"pm25"`
	FilterPercent *float64 `json:"filterPercent"`
	Outside       *float64 `json:"outside"`
}

type Ecobee struct {
	Mode   *string  `json:"mode"`
	Target *float64 `json:"target"`
	Inside *float64 `json:"inside"`
}

type Dyson struct {
	On     bool     `json:"on"`
	Hvac   *string  `json:"hvac"`
	Target *float64 `json:"target"`
	Auto   bool     `json:"auto"`
	Speed  float64  `json:"speed"`
	Night  bool     `json:"night"`
	// BCX12h: null when Home Assistant has no oscillating attribute.
	Oscillating *bool `json:"oscillating"`
}

type Vacuum struct {
	EntityID string   `json:"entityId"`
	Name     string   `json:"name"`
	State    string   `json:"state"`
	Battery  *float64 `json:"battery"`
	// BCX12h: the fan speed now and the speeds to pick from.
	FanSpeed     *string  `json:"fanSpeed"`
	FanSpeedList []string `json:"fanSpeedList"`
}

type TV struct {
	On         bool     `json:"on"`
	Source     *string  `json:"source"` // BCX12h: the input now and the inputs to pick from
	SourceList []string `json:"sourceList"`
}

type Battery struct {
	Name    string  `json:"name"`
	Percent float64 `json:"percent"`
	Note    *string `json:"note"`
}

// Action is a door action on an alert or card: text for the button, kind (ha.service, mode.set or open) and args.
type Action struct {
	Text string          `json:"text"`
	Kind string          `json:"kind"`
	Args json.RawMessage `json:"args"`
}

// Item is one house rule that fired (contract/home, rule 2).
type Item struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Label   string   `json:"label"`
	Lane    string   `json:"lane"`
	Score   int      `json:"score"`
	Title   string   `json:"title"`
	Big     string   `json:"big"`
	Sub     string   `json:"sub"`
	Actions []Action `json:"actions"`
}

// Settled is what settle (rule 4) decided for one run: items to post, ids to clear and the new state.
type Settled struct {
	Post  []string          `json:"post"`
	Clear []string          `json:"clear"`
	State map[string]*int64 `json:"state"`
}

func dom(id string) string {
	if i := strings.IndexByte(id, '.'); i >= 0 {
		return id[:i]
	}
	return id
}

func roomOf(id string) string {
	i := strings.IndexByte(id, '.')
	if i < 0 {
		return ""
	}
	name := id[i+1:]
	for _, p := range roomPrefixes {
		if strings.HasPrefix(name, p.prefix) {
			return p.room
		}
	}
	return ""
}

// num reads a value only when it is a plain decimal number, as rule 1 says.
func num(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		if plainNumber.MatchString(x) {
			f, err := strconv.ParseFloat(x, 64)
			return f, err == nil
		}
	}
	return 0, false
}

func numP(v any) *float64 {
	if f, ok := num(v); ok {
		return &f
	}
	return nil
}

func strp(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// fmtNum writes a number with no trailing ".0" (22, 21.5), as the contract's text rules say.
func fmtNum(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// nstr is fmtNum for a value that may be missing: "–".
func nstr(p *float64) string {
	if p == nil {
		return "–"
	}
	return fmtNum(*p)
}

func boolP(v any) *bool {
	if b, ok := v.(bool); ok {
		return &b
	}
	return nil
}

func attrStr(v any) *string {
	if str, ok := v.(string); ok && str != "" {
		return &str
	}
	return nil
}

// strList keeps the strings of a Home Assistant list attribute; anything else is an empty list.
func strList(v any) []string {
	out := []string{}
	l, _ := v.([]any)
	for _, x := range l {
		if str, ok := x.(string); ok {
			out = append(out, str)
		}
	}
	return out
}

func eqs(p *string, v string) bool { return p != nil && *p == v }

// TakeSnapshot works out the snapshot (rule 1) from Home Assistant states.
func TakeSnapshot(ents []mirror.Entity) Snapshot {
	sorted := append([]mirror.Entity{}, ents...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].EntityID < sorted[j].EntityID })
	m := make(map[string]mirror.Entity, len(sorted))
	for _, e := range sorted {
		m[e.EntityID] = e
	}
	attr := func(id, k string) any { return m[id].Attributes[k] }
	stateP := func(id string) *string {
		if e, ok := m[id]; ok {
			return &e.State
		}
		return nil
	}
	name := func(e mirror.Entity) string {
		if s, ok := e.Attributes["friendly_name"].(string); ok {
			return s
		}
		return e.EntityID
	}

	s := Snapshot{Lights: []Light{}, Scenes: sceneList(sorted), Devices: []Device{}, Batteries: []Battery{}, Updates: []string{}}
	for _, e := range sorted {
		if dom(e.EntityID) != "light" {
			continue
		}
		if _, isList := e.Attributes["entity_id"].([]any); isList { // a group
			continue
		}
		if hue, _ := e.Attributes["is_hue_group"].(bool); hue || e.EntityID == "light.paintbrush" {
			continue
		}
		bright := numP(e.Attributes["brightness"])
		if bright != nil {
			t := math.Trunc(*bright)
			bright = &t
		}
		s.Lights = append(s.Lights, Light{EntityID: e.EntityID, Name: name(e), Room: strp(roomOf(e.EntityID)),
			On: e.State == "on", Brightness: bright, Unavailable: e.State == "unavailable"})
	}
	for _, r := range []Room{{ID: "living", Name: "Living room"}, {ID: "kitchen", Name: "Kitchen"}, {ID: "bed", Name: "Bedroom"}, {ID: "bath", Name: "Bathroom"}} {
		for _, l := range s.Lights {
			if l.Room != nil && *l.Room == r.ID {
				r.Total++
				if l.On {
					r.Lit++
				}
			}
		}
		s.Rooms = append(s.Rooms, r)
	}
	for _, e := range sorted {
		switch dom(e.EntityID) {
		case "fan", "switch", "media_player", "cover":
			s.Devices = append(s.Devices, Device{EntityID: e.EntityID, Name: name(e), Domain: dom(e.EntityID), State: e.State, Room: strp(roomOf(e.EntityID))})
		}
	}

	var target *float64
	if t := numP(attr(dyClim, "temperature")); t != nil {
		r := math.Floor(*t + 0.5) // Math.round in the reference copy
		target = &r
	}
	pct := numP(attr(dyFan, "percentage"))
	speed := 0.0
	if pct != nil {
		speed = math.Floor(*pct/10 + 0.5)
	}
	auto, _ := attr(dyFan, "preset_mode").(string)
	s.Climate = Climate{
		Ecobee: Ecobee{Mode: stateP(ecobee), Target: numP(attr(ecobee, "temperature")), Inside: numP(attr(ecobee, "current_temperature"))},
		Dyson: Dyson{On: m[dyFan].State == "on", Hvac: stateP(dyClim), Target: target, Auto: auto == "Auto",
			Speed: speed, Night: m[dyNight].State == "on", Oscillating: boolP(attr(dyFan, "oscillating"))},
		PM25:          numP(m[pm25ID].State),
		FilterPercent: numP(m[filterID].State),
		Outside:       numP(attr(weatherID, "temperature")),
	}
	for _, e := range sorted {
		if dom(e.EntityID) == "vacuum" {
			s.Vacuum = &Vacuum{EntityID: e.EntityID, Name: name(e), State: e.State, Battery: numP(e.Attributes["battery_level"]),
				FanSpeed: attrStr(e.Attributes["fan_speed"]), FanSpeedList: strList(e.Attributes["fan_speed_list"])}
			break
		}
	}
	s.TV.SourceList = []string{}
	if tv, ok := m[tvID]; ok {
		s.TV.On = tv.State != "off" && tv.State != "unavailable"
		s.TV.Source, s.TV.SourceList = attrStr(tv.Attributes["source"]), strList(tv.Attributes["source_list"])
	}
	for _, e := range sorted {
		if dom(e.EntityID) != "sensor" || e.Attributes["device_class"] != "battery" || e.Attributes["unit_of_measurement"] != "%" {
			continue
		}
		if v, ok := num(e.State); ok && v <= 15 {
			var note *string
			if e.EntityID == tabBatt && m[tabState].State == "discharging" {
				note = strp("not charging")
			}
			s.Batteries = append(s.Batteries, Battery{Name: batteryWord.ReplaceAllString(name(e), ""), Percent: v, Note: note})
		}
	}
	sort.SliceStable(s.Batteries, func(i, j int) bool { return s.Batteries[i].Percent < s.Batteries[j].Percent })
	for _, e := range sorted {
		if dom(e.EntityID) == "update" && e.State == "on" {
			s.Updates = append(s.Updates, name(e))
		}
	}
	return s
}

func act(text, kind string, args map[string]any) Action {
	raw, err := json.Marshal(args)
	if err != nil { // only maps of strings, numbers and lists reach here
		panic(err)
	}
	return Action{Text: text, Kind: kind, Args: raw}
}

func ha(text, domain, service string, ids []string, data map[string]any) Action {
	if data == nil {
		data = map[string]any{}
	}
	return act(text, "ha.service", map[string]any{"domain": domain, "service": service, "entityId": ids, "data": data})
}

func open(text, screen string) Action { return act(text, "open", map[string]any{"screen": screen}) }

// kinds: the colour kind, the label and the lane of an alert, as in contract/home rule 2.
var kinds = map[string]struct{ kind, label, lane string }{
	"act":  {"warn", "Needs you", "now"},
	"sug":  {"live", "Suggestion", "today"},
	"live": {"live", "Happening", "today"},
	"fix":  {"plain", "To fix", "today"},
}

func item(id, k string, score int, title, why, big string, actions []Action) Item {
	sub := why
	if loc := sentenceEnd.FindStringIndex(why); loc != nil {
		sub = why[:loc[0]]
	}
	kd := kinds[k]
	return Item{ID: id, Kind: kd.kind, Label: kd.label, Lane: kd.lane, Score: score, Title: title, Big: big,
		Sub: strings.TrimSpace(sub), Actions: actions}
}

// HouseRules works out the alerts (rule 2) for a snapshot at the hub's local time "HH:MM", highest score first.
func HouseRules(s Snapshot, local string) []Item {
	parts := strings.SplitN(local, ":", 2)
	hh, _ := strconv.Atoi(parts[0])
	mm := 0
	if len(parts) == 2 {
		mm, _ = strconv.Atoi(parts[1])
	}
	hour := float64(hh) + float64(mm)/60
	var lit, ghost, offline []Light
	for _, l := range s.Lights {
		if l.On {
			lit = append(lit, l)
			if l.Brightness != nil && *l.Brightness == 0 {
				ghost = append(ghost, l)
			}
		}
		if l.Unavailable {
			offline = append(offline, l)
		}
	}
	late := hour >= 21 || hour < 4
	dy, eco, pm := s.Climate.Dyson, s.Climate.Ecobee, s.Climate.PM25
	out := []Item{}

	if dy.On && eqs(dy.Hvac, "heat") && !eqs(eco.Mode, "off") && eco.Target != nil && dy.Target != nil &&
		*dy.Target > *eco.Target+3 && eco.Inside != nil && *eco.Inside >= *eco.Target {
		out = append(out, item("fight", "act", 92,
			fmt.Sprintf("The Dyson is heating the living room to %s°", nstr(dy.Target)),
			fmt.Sprintf("It's already %s°, above the Ecobee's %s°, so the Ecobee sits idle while the Dyson keeps pushing heat.", nstr(eco.Inside), nstr(eco.Target)),
			nstr(dy.Target)+"°",
			[]Action{ha("Dyson to 22°", "climate", "set_temperature", []string{dyClim}, map[string]any{"temperature": 22}),
				ha("Dyson heat off, fan stays on", "climate", "set_hvac_mode", []string{dyClim}, map[string]any{"hvac_mode": "cool"})}))
	}
	if pm != nil && *pm >= 35 && !(dy.On && dy.Auto) {
		score := 70
		if *pm >= 75 {
			score = 88
		}
		state := "off"
		if dy.On {
			state = "on fan speed " + fmtNum(dy.Speed)
		}
		out = append(out, item("air", "act", score, "Living room air is poor: PM2.5 "+nstr(pm),
			fmt.Sprintf("Well above the 15 µg/m³ daily guideline. The Dyson is %s, and its filter has %s%% left.", state, nstr(s.Climate.FilterPercent)),
			nstr(pm),
			[]Action{ha("Purify on Auto", "fan", "turn_on", []string{dyFan}, map[string]any{"preset_mode": "Auto"}), open("Dyson remote", "dyson")}))
	}
	if pm != nil && *pm >= 35 && dy.On && dy.Auto {
		night := "Night mode on"
		if dy.Night {
			night = "Night mode off"
		}
		out = append(out, item("airlive", "live", 45, "Purifying: PM2.5 "+nstr(pm),
			"The Dyson is on Auto and slows down as the air clears.", nstr(pm),
			[]Action{ha(night, "switch", "toggle", []string{dyNight}, nil)}))
	}
	if len(ghost) > 0 {
		var rooms []string
		seen := map[string]bool{}
		for _, l := range ghost {
			r := "other"
			if l.Room != nil {
				if n, ok := roomNames[*l.Room]; ok {
					r = n
				}
			}
			if !seen[r] {
				seen[r] = true
				rooms = append(rooms, r)
			}
		}
		ids := make([]string, 0, len(ghost))
		for _, l := range ghost {
			ids = append(ids, l.EntityID)
		}
		out = append(out, item("ghost", "act", 66, fmt.Sprintf(`%d lights are "on" at 0%%`, len(ghost)),
			fmt.Sprintf("In the %s. They look off but stay powered and count as on. A scene probably left them at minimum.", strings.Join(rooms, ", ")),
			strconv.Itoa(len(ghost)), []Action{ha("Turn them off", "light", "turn_off", ids, nil)}))
	}
	if late && len(lit) > 8 {
		title := "Winding down?"
		if hour >= 23.5 || hour < 4 {
			title = "Bedtime?"
		}
		out = append(out, item("wind", "sug", 60, title, fmt.Sprintf("It's %s and %d lights are on.", local, len(lit)),
			strconv.Itoa(len(lit)), []Action{act("Bedtime", "mode.set", map[string]any{"mode": "sleep"}),
				ha("Chill", "scene", "turn_on", []string{"scene.living_room_livingroom_night_chill", "scene.bedroom_bedroom_relax"}, nil)}))
	}
	if s.TV.On {
		out = append(out, item("tv", "live", 75, "TV is on", "The TV wall lights are one tap away.", "!", []Action{open("TV wall", "tv")}))
	}
	if b := s.Batteries; len(b) > 0 {
		score := 50
		if b[0].Percent <= 5 {
			score = 55
		}
		title := fmt.Sprintf("%d batteries low", len(b))
		if len(b) == 1 {
			title = b[0].Name + " battery is low"
		}
		var parts []string
		for _, x := range b {
			p := fmt.Sprintf("%s %s%%", x.Name, fmtNum(x.Percent))
			if x.Note != nil {
				p += " (" + *x.Note + ")"
			}
			parts = append(parts, p)
		}
		out = append(out, item("batt", "fix", score, title, strings.Join(parts, " · "), fmtNum(b[0].Percent)+"%", []Action{}))
	}
	if len(offline) > 0 {
		names := make([]string, 0, len(offline))
		for _, l := range offline {
			names = append(names, l.Name)
		}
		title := fmt.Sprintf("%d light offline", len(offline))
		if len(offline) > 1 {
			title = fmt.Sprintf("%d lights offline", len(offline))
		}
		out = append(out, item("offline", "fix", 35, title,
			strings.Join(names, ", ")+". Amber rings on the plan show where they are.", strconv.Itoa(len(offline)),
			[]Action{open("Show on plan", "plan")}))
	}
	if n := len(s.Updates); n > 0 {
		title := fmt.Sprintf("%d update waiting", n)
		if n > 1 {
			title = fmt.Sprintf("%d updates waiting", n)
		}
		out = append(out, item("upd", "fix", 30, title, strings.Join(s.Updates, ", "), strconv.Itoa(n), []Action{}))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

// ToCard is rule 3: the feed card for an alert.
func ToCard(it Item) cards.Card {
	acts := make([]cards.Action, 0, len(it.Actions))
	for _, a := range it.Actions {
		acts = append(acts, cards.Action{Label: a.Text, Kind: a.Kind, Args: a.Args})
	}
	return cards.Card{ID: "home:" + it.ID, Kind: cards.KindMessage, Lane: it.Lane, Title: it.Title, Body: it.Sub,
		Items: []cards.Item{{Label: it.Label, Value: it.Big}}, Actions: acts}
}

// Settle is rule 4. An item not in state is posted; one that goes missing is kept for 5 minutes, then cleared.
func Settle(state map[string]*int64, ids []string, now int64) Settled {
	next := make(map[string]*int64, len(state))
	for k, v := range state {
		next[k] = v
	}
	in := make(map[string]bool, len(ids))
	post, clear := []string{}, []string{}
	for _, id := range ids {
		in[id] = true
		if _, ok := next[id]; !ok {
			post = append(post, id)
		}
		next[id] = nil
	}
	keys := make([]string, 0, len(next))
	for k := range next {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, id := range keys {
		if in[id] {
			continue
		}
		if next[id] == nil {
			t := now
			next[id] = &t
		} else if now-*next[id] >= 300000 {
			clear = append(clear, id)
			delete(next, id)
		}
	}
	return Settled{Post: post, Clear: clear, State: next}
}

// Recorded is rule 5: which entities go into the house recording.
func Recorded(entityID string, attrs map[string]any) bool {
	switch dom(entityID) {
	case "light", "update", "vacuum":
		return true
	case "sensor":
		if attrs["device_class"] == "battery" {
			return true
		}
	}
	for _, r := range roles {
		if r == entityID {
			return true
		}
	}
	return false
}

// Rec is one line of the house recording (contract/home, "The recording").
type Rec struct {
	Type       string          `json:"type"`
	T          int64           `json:"t"`
	Local      string          `json:"local"`
	States     []mirror.Entity `json:"states"`
	EntityID   string          `json:"entityId"`
	State      *string         `json:"state"`
	Attributes map[string]any  `json:"attributes"`
}

// Replayed is one post or clear that a replay finds (rule 6).
type Replayed struct {
	T     int64  `json:"t"`
	Post  string `json:"post,omitempty"`
	Clear string `json:"clear,omitempty"`
}

// Replay is rule 6: it runs rules 1, 2 and 4 over a day of recording and returns the posts and clears it makes.
func Replay(lines []Rec) []Replayed {
	ents := map[string]mirror.Entity{}
	st := map[string]*int64{}
	out := []Replayed{}
	for _, l := range lines {
		switch l.Type {
		case "snapshot":
			ents = map[string]mirror.Entity{}
			for _, e := range l.States {
				ents[e.EntityID] = e
			}
		case "state":
			if l.State == nil {
				delete(ents, l.EntityID)
			} else {
				ents[l.EntityID] = mirror.Entity{EntityID: l.EntityID, State: *l.State, Attributes: l.Attributes}
			}
		}
		list := make([]mirror.Entity, 0, len(ents))
		for _, e := range ents {
			list = append(list, e)
		}
		items := HouseRules(TakeSnapshot(list), l.Local)
		r := Settle(st, itemIDs(items), l.T)
		st = r.State
		for _, id := range r.Post {
			out = append(out, Replayed{T: l.T, Post: id})
		}
		for _, id := range r.Clear {
			out = append(out, Replayed{T: l.T, Clear: id})
		}
	}
	return out
}

func itemIDs(items []Item) []string {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return ids
}
