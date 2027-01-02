package share

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/store"
)

const aHash = "c12fe1c06bba254a9dc9f519b335aa7c1367a88a"

// sendRig is a made-up home: p1 has a phone and a PC, p2 a phone, the house a wall tablet.
type sendRig struct {
	t      *testing.T
	a      *api
	mux    *http.ServeMux
	clock  int64
	people int
	magnet []string // what the PC was asked to download
	noPC   bool
	kept   []string // thing + file sha
	keepNo error
}

var homeDevices = []Device{{"phone", "s25", "", "p1"}, {"pc", "desk", "", "p1"}, {"phone2", "other", "", "p2"}, {"wall", "wall", "", ""}}

func newSendRig(t *testing.T) *sendRig {
	s, err := store.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	g := &sendRig{t: t, clock: 1_800_000_000_000, people: 2}
	g.a = newAPI(s, func(r *http.Request) Caller {
		for _, d := range homeDevices {
			if d.ID == r.Header.Get("X-Device") {
				return Caller{Person: d.Person, Device: d.ID}
			}
		}
		return Caller{}
	}, t.TempDir(), nil, Ways{
		Devices: func() []Device { return append([]Device{}, homeDevices...) },
		People:  func() int { return g.people },
		Torrent: func(m string) error {
			if g.noPC {
				return errors.New("the PC is not connected")
			}
			g.magnet = append(g.magnet, m)
			return nil
		},
		Things: func(r *http.Request) bool { return r.Header.Get("X-Device") != "wall" },
		Keep: func(_ *http.Request, thing string, f Kept, _ map[string]any) error {
			g.kept = append(g.kept, thing+" "+f.Name)
			return g.keepNo
		},
	})
	g.a.now = func() int64 { g.clock++; return g.clock }
	g.mux = http.NewServeMux()
	g.a.register(g.mux)
	return g
}

func (g *sendRig) send(device, method, path, ctype, body string, want int) map[string]any {
	g.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-Device", device)
	r.Header.Set("Content-Type", ctype)
	w := httptest.NewRecorder()
	g.mux.ServeHTTP(w, r)
	if w.Code != want {
		g.t.Fatalf("%s %s as %q: %d, want %d: %s", method, path, device, w.Code, want, w.Body)
	}
	var out map[string]any
	if b := bytes.TrimSpace(w.Body.Bytes()); len(b) > 0 && b[0] == '[' {
		b = append(append([]byte(`{"list":`), b...), '}')
		_ = json.Unmarshal(b, &out)
	} else {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func (g *sendRig) call(device, method, path, body string, want int) map[string]any {
	g.t.Helper()
	return g.send(device, method, path, "application/json", body, want)
}

func (g *sendRig) file(device, name, data, target string) map[string]any {
	g.t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	if target != "" {
		w.WriteField("target", target)
	}
	p, _ := w.CreateFormFile("file", name)
	p.Write([]byte(data))
	w.Close()
	return g.send(device, "POST", "/v1/share", w.FormDataContentType(), b.String(), 200)
}

func (g *sendRig) sentTo(device, as string) []any {
	g.t.Helper()
	return g.call(device, "GET", "/v1/share/sent?as="+as, "", 200)["list"].([]any)
}

func (g *sendRig) waiting(device string) int {
	g.t.Helper()
	return len(g.call(device, "GET", "/v1/share?status=waiting", "", 200)["list"].([]any))
}

var at0 = time.UnixMilli(1_800_000_000_000)

func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const aPNG = "\x89PNG\r\n\x1a\n made up"

func names(out map[string]any) string {
	n := []string{}
	for _, x := range out["targets"].([]any) {
		n = append(n, x.(map[string]any)["name"].(string))
	}
	return strings.Join(n, ", ")
}

// A capture goes from the PC to the phone: read by it alone, with its file, until it says it has it.
func TestAPictureGoesToThePhone(t *testing.T) {
	g := newSendRig(t)
	ask := func() string {
		return names(g.call("pc", "GET", "/v1/share/targets?kind=image&ext=PNG&size=99", "", 200))
	}
	if got := ask(); got != "A Thing, To file" {
		t.Errorf("before the phone's app takes things: %s", got)
	}
	g.sentTo("phone", "phone")
	g.sentTo("phone2", "phone")
	if got := ask(); got != "Phone, A Thing, To file" {
		t.Errorf("the list: %s", got)
	}
	out := g.file("pc", "snap.png", aPNG, `{"type":"device","device":"phone"}`)
	if out["status"] != "sent" || out["error"] != nil {
		t.Fatalf("sent: %v", out)
	}
	id := out["id"].(string)
	got := g.sentTo("phone", "phone")
	if len(got) != 1 || len(g.sentTo("phone2", "phone")) != 0 {
		t.Fatalf("on its way: %v", got)
	}
	sh := got[0].(map[string]any)
	if to := sh["to"].(map[string]any); to["from"] != "desk" || sh["untrusted"] != true {
		t.Errorf("who sent it: %v", sh)
	}
	sha := "/v1/files/" + strings.TrimPrefix(sh["fileRef"].(string), "sha256:")
	g.call("phone", "GET", sha, "", 200)
	g.call("phone2", "GET", sha, "", 404)
	if g.waiting("pc") != 0 {
		t.Error("what was sent does not wait in To file")
	}

	cs := g.a.cards(at0)
	if len(cs) != 1 || cs[0].For != "phone" || cs[0].Alert[0] != "phone" || cs[0].Title != "From desk" || cs[0].Body != "A picture" || strings.Contains(jsonText(t, cs), "snap") {
		t.Errorf("the card: %+v", cs)
	}
	g.call("phone2", "POST", "/v1/share/"+id+"/took", "", 404)
	g.call("phone", "POST", "/v1/share/"+id+"/took", "", 204)
	g.call("phone", "POST", "/v1/share/"+id+"/took", "", 204)
	if len(g.sentTo("phone", "phone")) != 0 || len(g.a.cards(at0)) != 0 {
		t.Error("taken, it is still on its way")
	}
	g.call("phone", "GET", sha, "", 200) // Save comes after the notification
}

// Undo takes it back; so does sending it elsewhere. What nobody takes in a day is in To file again. All of it outlives a restart.
func TestSentAndNotTaken(t *testing.T) {
	g := newSendRig(t)
	g.sentTo("phone", "phone")
	g.sentTo("wall", "tablet")
	to := func(d string) string {
		return `{"kind":"text","text":"gate code is on the fridge","target":{"type":"device","device":"` + d + `"}}`
	}
	a := g.call("pc", "POST", "/v1/share", to("phone"), 200)["id"].(string)
	g.call("pc", "POST", "/v1/share/"+a+"/dismiss", "", 200)
	g.call("phone", "POST", "/v1/share/"+a+"/took", "", 204) // it had it already: no harm, and it stays dismissed
	if len(g.sentTo("phone", "phone")) != 0 {
		t.Error("undone, it still arrives")
	}
	b := g.call("pc", "POST", "/v1/share", to("phone"), 200)["id"].(string)
	g.call("pc", "POST", "/v1/share/"+b+"/file", `{"target":{"type":"device","device":"wall"}}`, 200)
	if len(g.sentTo("phone", "phone")) != 0 || len(g.sentTo("wall", "tablet")) != 1 {
		t.Error("sent elsewhere, it is at both or at none")
	}
	g.a = newAPI(g.a.s, g.a.who, g.a.files, nil, g.a.ways)
	g.a.now = func() int64 { return g.clock }
	g.mux = http.NewServeMux()
	g.a.register(g.mux)
	if len(g.a.cards(at0)) != 1 || !strings.Contains(names(g.call("pc", "GET", "/v1/share/targets?kind=text", "", 200)), "Phone") {
		t.Error("a restart forgot what is on its way, or who takes things")
	}
	g.clock += 25 * hourMs
	if g.waiting("pc") != 1 {
		t.Error("nobody took it for a day: it should be in To file")
	}
	g.call("pc", "POST", "/v1/share/"+b+"/file", `{"target":{"type":"hub"}}`, 200)
	if g.waiting("pc") != 1 || len(g.sentTo("wall", "tablet")) != 0 {
		t.Error("back in To file, it is still on its way")
	}
}

// What a target refuses waits in To file, and the answer says why.
func TestNothingIsLostWhenATargetRefuses(t *testing.T) {
	g := newSendRig(t)
	g.sentTo("phone2", "phone")
	link := `"kind":"link","url":"https://shop.example/a"`
	for i, c := range []struct{ device, target, want string }{
		{"pc", `{"type":"device","device":"phone2"}`, "does not take this"}, // another person's
		{"pc", `{"type":"device","device":"phone"}`, "does not take this"},  // its app has never asked
		{"pc", `{"type":"device"}`, "must be named"},
		{"pc", `{"type":"torrent"}`, "no magnet link"},
		{"pc", `{"type":"thing","thing":"t1"}`, "a picture or a PDF"},
		{"wall", `{"type":"thing","thing":"t1"}`, "may not open Things"},
		{"pc", `{"type":"moon"}`, "target must be"},
	} {
		out := g.call(c.device, "POST", "/v1/share", `{`+link+`,"target":`+c.target+`}`, 200)
		if e, _ := out["error"].(string); out["status"] != "waiting" || !strings.Contains(e, c.want) || g.waiting(c.device) != i+1 && c.device == "pc" && i < 5 {
			t.Errorf("%s: %v", c.target, out)
		}
	}
	g.call("phone", "GET", "/v1/share/sent?as=fridge", "", 422)
	g.call("", "GET", "/v1/share/sent?as=phone", "", 403)
	g.call("pc", "GET", "/v1/share/targets?kind=song", "", 422)
	g.call("pc", "GET", "/v1/share/targets?kind=file&size=-1", "", 422)
}

// filez-011, torrentz-055: a magnet shared on the phone is downloaded by the PC, and is no longer a task.
func TestAMagnetIsInTorrentz(t *testing.T) {
	g := newSendRig(t)
	m := "magnet:?xt=urn:btih:" + aHash + "&dn=Harbour&tr=https://tracker.example/a"
	body, _ := json.Marshal(map[string]string{"kind": "text", "text": m})
	// Today's phone: it files the suggestion as it got it.
	out := g.call("phone", "POST", "/v1/share", string(body), 200)
	if s := out["suggestion"].(map[string]any); s["target"].(map[string]any)["type"] != "torrent" {
		t.Fatalf("a magnet is %v", s)
	}
	back, _ := json.Marshal(out["suggestion"])
	g.call("phone", "POST", "/v1/share/"+out["id"].(string)+"/file", string(back), 200)
	// A share that carries it as its address, and words of its own.
	both, _ := json.Marshal(map[string]any{"kind": "link", "text": "look", "url": m, "target": map[string]string{"type": "torrent"}})
	if out := g.call("phone", "POST", "/v1/share", string(both), 200); out["status"] != "filed" {
		t.Errorf("with words beside it: %v", out)
	}
	if len(g.magnet) != 2 || g.magnet[0] != m || g.magnet[1] != m {
		t.Errorf("the PC was asked for %v", g.magnet)
	}
	g.noPC = true
	out = g.call("phone", "POST", "/v1/share", strings.TrimSuffix(string(body), "}")+`,"target":{"type":"torrent"}}`, 200)
	if out["status"] != "waiting" || out["error"] != "the PC is not connected" {
		t.Errorf("the PC is off: %v", out)
	}
}

// A .torrent file goes to the PC as it is, once its app takes files.
func TestATorrentFileGoesToThePC(t *testing.T) {
	g := newSendRig(t)
	out := g.file("phone", "Harbour.torrent", "d8:announce", `{"type":"torrent"}`)
	if out["status"] != "waiting" || out["error"] != "the PC takes no files yet" {
		t.Errorf("no PC app takes files: %v", out)
	}
	g.sentTo("pc", "pc")
	out = g.file("phone", "Harbour.torrent", "d8:announce", `{"type":"torrent"}`)
	if got := g.sentTo("pc", "pc"); out["status"] != "sent" || len(got) != 1 {
		t.Errorf("to the PC: %v, %v", out, got)
	}
	if len(g.a.cards(at0)) != 0 {
		t.Error("the PC hears it on its line, not as a card")
	}
}

func TestAReceiptGoesToAThing(t *testing.T) {
	g := newSendRig(t)
	if out := g.file("phone", "bill.png", aPNG, `{"type":"thing","thing":"t1"}`); out["status"] != "filed" || len(g.kept) != 1 || g.kept[0] != "t1 bill.png" {
		t.Errorf("%v, %v", out, g.kept)
	}
	g.keepNo = Refuse("that thing is not there")
	if out := g.file("phone", "bill.png", aPNG, `{"type":"thing","thing":"t9"}`); out["status"] != "waiting" || out["error"] != "that thing is not there" {
		t.Errorf("%v", out)
	}
	if out := g.call("phone", "POST", "/v1/share/receipt", `{"words":"Costco\n2026-12-03\nTotal 12.50"}`, 200); out["shop"] != "Costco" || out["price"] != 1250.0 || out["warranty"] != nil {
		t.Errorf("read: %v", out)
	}
	g.call("phone", "POST", "/v1/share/receipt", `{"words":"`+strings.Repeat("a", wordsMax)+`"}`, 413)
	g.call("phone", "POST", "/v1/share/receipt", `no`, 400)
}
