package share

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tudy/tuditek-hub/core/cards"
)

// "Send to" (contract/share, "Send to"): one list for every app, and a share handed to another device. The device that gets
// it reads it with GET /v1/share/sent and says when it has it. Its rules are in sendrules.go.

const (
	takersState = "share_takers"
	wordsMax    = 64 << 10
)

// Ways are the doors out of this module. Any may be nil: what it opens is then not offered.
type Ways struct {
	Devices func() []Device            // every live device with a key that may write
	People  func() int                 // how many people the home has
	Torrent func(magnet string) error  // asks the PC to download it
	Things  func(r *http.Request) bool // the caller may open Things
	// Keep puts a kept file on a thing, with the fields the person accepted. Its error is told to the person.
	Keep func(r *http.Request, thing string, f Kept, fields map[string]any) error
}

// Kept is a file in the hub's files folder.
type Kept struct{ SHA, Name string }

// SentTo is the device a share is handed to.
type SentTo struct {
	Device string `json:"device"`
	As     string `json:"as"`
	At     int64  `json:"at"`
	From   string `json:"from"` // the name of the device that sent it, "" for a browser
}

// taker is a device whose app takes what is sent to it: it has asked at least once.
type taker struct {
	As string `json:"as"`
	At int64  `json:"at"` // last asked, at most a day behind on disk
}

func (a *api) sendRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/share/targets", a.targets)
	mux.HandleFunc("GET /v1/share/sent", a.listSent)
	mux.HandleFunc("POST /v1/share/{id}/took", a.took)
	mux.HandleFunc("POST /v1/share/receipt", a.receipt)
}

// loadSent reads what is on its way, and who takes things. After it both are kept in memory.
func (a *api) loadSent() {
	a.sent, a.takers = map[string]Share{}, map[string]taker{}
	rs, err := live[Share](a.s, tblShares)
	if err != nil {
		log.Printf("share: %v", err)
	}
	for _, r := range rs {
		if r.V.Status == "sent" && r.V.To != nil {
			a.sent[r.ID] = r.V
		}
	}
	kept, err := a.s.States(takersState)
	if b := kept[""]; err == nil && b != nil {
		err = json.Unmarshal(b, &a.takers)
	}
	if err != nil {
		log.Printf("share: %v", err) // each app asks again within its next start
	}
}

// keep writes a share and remembers whether it is on its way. Call it with mu held.
func (a *api) keep(sh Share, at int64) error {
	if err := put(a.s, tblShares, sh.ID, at, sh); err != nil {
		return err
	}
	a.sentMu.Lock()
	defer a.sentMu.Unlock()
	delete(a.sent, sh.ID)
	if sh.Status == "sent" {
		a.sent[sh.ID] = sh
	}
	return nil
}

// around is the devices that can be sent something, in the order of their ids.
func (a *api) around() []Device {
	if a.ways.Devices == nil {
		return nil
	}
	a.sentMu.Lock()
	defer a.sentMu.Unlock()
	out := []Device{}
	for _, d := range a.ways.Devices() {
		if t, ok := a.takers[d.ID]; ok {
			d.As = t.As
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(x, y Device) int { return strings.Compare(x.ID, y.ID) })
	return out
}

func (a *api) home(r *http.Request) Home {
	h := Home{Me: a.who(r), Devices: a.around(), Torrents: a.ways.Torrent != nil,
		Things: a.ways.Keep != nil && a.ways.Things != nil && a.ways.Things(r)}
	if a.ways.People != nil {
		h.People = a.ways.People()
	}
	return h
}

func (a *api) targets(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !slices.Contains([]string{"link", "text", "image", "file", "torrent"}, q.Get("kind")) {
		writeErr(w, errBad("kind is link, text, image, file or torrent"))
		return
	}
	var size int64
	if s := q.Get("size"); s != "" {
		if err := json.Unmarshal([]byte(s), &size); err != nil || size < 0 {
			writeErr(w, errBad("size is a number of bytes"))
			return
		}
	}
	reply(w, map[string]any{"targets": Targets(What{Kind: q.Get("kind"), Ext: strings.ToLower(q.Get("ext")), Size: size}, a.home(r))})
}

// settle carries out one target on sh: it sets its status, and where it went. Call it with mu held.
func (a *api) settle(r *http.Request, sh *Share, req fileReq) error {
	c := a.who(r)
	to, now := req.Target.Type, a.now()
	if to != "device" && to != "hub" {
		if to == "torrent" && sh.FileRef != nil { // the hub opens no file, so the PC gets it as it is
			return a.hand(r, sh, "", now)
		}
		filed, err := a.file(r, ownerOf(c), *sh, req)
		if err != nil {
			return err
		}
		sh.Status, sh.FiledAs, sh.To = "filed", &filed, nil
		return nil
	}
	if to == "hub" {
		sh.Status, sh.FiledAs, sh.To = "waiting", nil, nil
		return nil
	}
	if req.Target.Device == "" {
		return errBad("a device must be named")
	}
	return a.hand(r, sh, req.Target.Device, now)
}

// hand sends sh to a device; "" is the PC that asked last.
func (a *api) hand(r *http.Request, sh *Share, device string, now int64) error {
	if device != "" && sh.Status == "sent" && sh.To != nil && sh.To.Device == device {
		return nil // a lost answer: it is on its way once
	}
	h := a.home(r)
	what := whatIs(*sh)
	var to *Device
	a.sentMu.Lock()
	for i, d := range h.Devices {
		if device == "" && d.As == "pc" && reaches(h, d) && (to == nil || a.takers[d.ID].At > a.takers[to.ID].At) ||
			device != "" && d.ID == device && reaches(h, d) && fits(d.As, what) {
			to = &h.Devices[i]
		}
	}
	a.sentMu.Unlock()
	if to == nil {
		if device == "" {
			return errBad("the PC takes no files yet")
		}
		return errBad("that device does not take this")
	}
	from := ""
	if a.ways.Devices != nil {
		for _, d := range a.ways.Devices() {
			if d.ID == h.Me.Device {
				from = d.Name
			}
		}
	}
	sh.Status, sh.FiledAs = "sent", &FiledAs{"device", to.ID}
	sh.To = &SentTo{Device: to.ID, As: to.As, At: now, From: from}
	return nil
}

// toThing puts the share's file on a thing.
func (a *api) toThing(r *http.Request, sh Share, req fileReq) (FiledAs, error) {
	if a.ways.Keep == nil || a.ways.Things == nil || !a.ways.Things(r) {
		return FiledAs{}, errBad("this device may not open Things")
	}
	if sh.FileRef == nil || req.Target.Thing == "" {
		return FiledAs{}, errBad("a thing takes a picture or a PDF, and must be named")
	}
	f := Kept{SHA: strings.TrimPrefix(*sh.FileRef, "sha256:")}
	if sh.FileName != nil {
		f.Name = *sh.FileName
	}
	if err := a.ways.Keep(r, req.Target.Thing, f, req.Fields); err != nil {
		return FiledAs{}, err
	}
	return FiledAs{"thing", req.Target.Thing}, nil
}

// toTorrentz asks the PC to download the magnet in the share's own text.
func (a *api) toTorrentz(sh Share) (FiledAs, error) {
	m := FindMagnet(sh.Text)
	if m == nil {
		return FiledAs{}, errBad("there is no magnet link in this")
	}
	if a.ways.Torrent == nil {
		return FiledAs{}, errBad("the PC is not connected")
	}
	if err := a.ways.Torrent(m.Link); err != nil {
		return FiledAs{}, errBad(err.Error())
	}
	return FiledAs{"torrent", m.Hash}, nil
}

// listSent is what waits for the device that asks, oldest first. Asking is how an app says that it takes things.
func (a *api) listSent(w http.ResponseWriter, r *http.Request) {
	c, as := a.who(r), r.URL.Query().Get("as")
	if c.Device == "" {
		http.Error(w, "only a device's own key may do this", http.StatusForbidden)
		return
	}
	if !slices.Contains(takes, as) {
		writeErr(w, errBad("as is phone, tablet, pc or tv"))
		return
	}
	a.sentMu.Lock()
	defer a.sentMu.Unlock()
	was, now := a.takers[c.Device], a.now()
	a.takers[c.Device] = taker{As: as, At: now}
	if was.As != as || now-was.At > 24*hourMs {
		b, err := json.Marshal(a.takers)
		if err == nil {
			err = a.s.SaveState(takersState, b)
		}
		if err != nil {
			delete(a.takers, c.Device)
			writeErr(w, err)
			return
		}
	}
	out := []Share{}
	for _, sh := range a.sent {
		if sh.To.Device == c.Device {
			out = append(out, sh)
		}
	}
	slices.SortFunc(out, func(x, y Share) int {
		if x.To.At != y.To.At {
			return int(x.To.At - y.To.At)
		}
		return strings.Compare(x.ID, y.ID)
	})
	reply(w, out)
}

// took is the device saying it has it. Twice is once.
func (a *api) took(w http.ResponseWriter, r *http.Request) {
	c := a.who(r)
	a.mu.Lock()
	defer a.mu.Unlock()
	cur, ok, err := find[Share](a.s, tblShares, r.PathValue("id"))
	switch {
	case err != nil:
		writeErr(w, err)
		return
	case !ok || c.Device == "" || cur.V.To == nil || cur.V.To.Device != c.Device:
		http.Error(w, "nothing was sent here under that id", http.StatusNotFound)
		return
	case cur.V.Status == "sent":
		cur.V.Status = "filed"
		if err := a.keep(cur.V, stamp(a.now(), cur.At)); err != nil {
			writeErr(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// receipt reads the words of a receipt for the sheet of "Keep with a Thing". Nothing is stored or logged.
func (a *api) receipt(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Words string `json:"words"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, wordsMax)).Decode(&body); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			http.Error(w, "too many words", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "the body is not JSON", http.StatusBadRequest)
		return
	}
	latest := time.UnixMilli(a.now()).UTC().Add(14 * time.Hour) // today where the day is furthest on
	reply(w, ReadReceipt(body.Words, latest.Format(time.DateOnly)))
}

// readTarget reads the target and fields that came with a share; "" is none.
func readTarget(target, fields string) (*fileReq, error) {
	if target == "" {
		return nil, nil
	}
	req := &fileReq{}
	if json.Unmarshal([]byte(target), &req.Target) != nil || fields != "" && json.Unmarshal([]byte(fields), &req.Fields) != nil {
		return nil, errBad("target and fields must be JSON objects")
	}
	return req, nil
}

var madeOf = map[string]string{"image": "A picture", "file": "A file", "link": "A link", "text": "Words"}

// cards are what rings on a phone or a tablet that something was sent to. A card is seen by everybody, so it says only
// what kind of thing it is and which device sent it.
func (a *api) cards(time.Time) []cards.Card {
	a.sentMu.Lock()
	defer a.sentMu.Unlock()
	out := []cards.Card{}
	for id, sh := range a.sent {
		if sh.To.As != "phone" && sh.To.As != "tablet" {
			continue // the PC and the TV hear of it on their line
		}
		title := "Sent to you"
		if sh.To.From != "" {
			title = "From " + sh.To.From
		}
		out = append(out, cards.Card{ID: "sent:" + id, Kind: cards.KindMessage, Lane: cards.LaneToday, Source: "Send to", Title: title,
			Body: madeOf[sh.Kind], UpdatedAt: sh.To.At, Alert: []string{sh.To.As}, Ring: id, For: sh.To.Device})
	}
	slices.SortFunc(out, func(x, y cards.Card) int { return strings.Compare(x.ID, y.ID) })
	return out
}
