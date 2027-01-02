package things

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/search"
	"github.com/tudy/tuditek-hub/core/store"
	"github.com/tudy/tuditek-hub/modules/share"
)

type fixture struct {
	t     *testing.T
	m     *Module
	mux   *http.ServeMux
	who   Caller
	clock int64
}

func newFixture(t *testing.T) *fixture {
	s, err := store.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := &fixture{t: t, m: New(s, filepath.Join(t.TempDir(), "files")), mux: http.NewServeMux(), who: Caller{Key: "device", Person: "p1", People: 1}}
	f.m.now = func() int64 { return f.clock }
	Routes(f.mux, f.m, func(*http.Request) Caller { return f.who })
	return f
}

func (f *fixture) send(r *http.Request) *httptest.ResponseRecorder {
	f.clock++
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, r)
	return rec
}

func (f *fixture) do(method, path, body string) *httptest.ResponseRecorder {
	return f.send(httptest.NewRequest(method, path, strings.NewReader(body)))
}

// form is a file as the phone sends it.
func form(path, kind, name string, data []byte) *http.Request {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	w.WriteField("kind", kind)
	p, _ := w.CreateFormFile("file", name)
	p.Write(data)
	w.Close()
	r := httptest.NewRequest("POST", path, &b)
	r.Header.Set("Content-Type", w.FormDataContentType())
	return r
}

// fileOf makes a real file of this kind, size and sides; seed makes two of them differ.
func fileOf(t *testing.T, mime string, size, width, height int, seed string) []byte {
	t.Helper()
	var b bytes.Buffer
	switch {
	case strings.HasPrefix(mime, "image/"):
		img := image.NewRGBA(image.Rect(0, 0, width, height))
		for i := range img.Pix {
			img.Pix[i] = seed[0]
		}
		if mime == "image/png" {
			png.Encode(&b, img)
		} else {
			jpeg.Encode(&b, img, nil)
		}
	case mime == "application/pdf":
		b.WriteString("%PDF-1.7\n" + seed)
	default:
		b.WriteString("<!DOCTYPE html><html>" + seed)
	}
	if n := size - b.Len(); n > 0 {
		b.Write(make([]byte, n))
	}
	return b.Bytes()
}

// holds checks got against want, which names only what matters.
func holds(t *testing.T, at string, got, want any) {
	t.Helper()
	w, ok := want.(map[string]any)
	g, is := got.(map[string]any)
	if !ok || !is {
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", at, got, want)
		}
		return
	}
	for k, v := range w {
		holds(t, at+"."+k, g[k], v)
	}
}

// The contract's stories, over HTTP, with a clock that says 1 at the first step and one more at each.
func TestStories(t *testing.T) {
	all := readCases(t)
	var callers map[string]Caller
	var stories []struct {
		Name   string
		People int
		Steps  []struct {
			As, Do string
			Body   json.RawMessage
			File   *struct {
				SHA256, Kind, Name, Mime string
				Size, Width, Height      int
			}
			Expect map[string]any
		}
	}
	if err := json.Unmarshal(all["callers"], &callers); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(all["stories"], &stories); err != nil {
		t.Fatal(err)
	}
	if len(stories) != 19 {
		t.Errorf("%d stories, want the contract's 19", len(stories))
	}
	for _, c := range stories {
		f := newFixture(t)
		letters := []string{} // a file's real SHA-256, then its letter in the cases
		for i, s := range c.Steps {
			f.who = callers[s.As]
			f.who.People = c.People
			method, path, _ := strings.Cut(s.Do, " ")
			path = strings.NewReplacer(pairsBack(letters)...).Replace(path)
			r := httptest.NewRequest(method, path, bytes.NewReader(s.Body))
			if s.File != nil {
				r = form(path, s.File.Kind, s.File.Name, fileOf(t, s.File.Mime, s.File.Size, s.File.Width, s.File.Height, s.File.SHA256))
			} else if len(s.Body) > 0 {
				r = httptest.NewRequest(method, path, strings.NewReader(strings.NewReplacer(pairsBack(letters)...).Replace(string(s.Body))))
			}
			before := len(f.kept())
			rec := f.send(r)
			if s.File != nil && rec.Code < 300 {
				for _, sha := range f.kept() {
					if !slices.Contains(letters, sha) {
						letters = append(letters, sha, s.File.SHA256)
					}
				}
			} else if s.File != nil && len(f.kept()) != before {
				t.Errorf("%s, step %d: a refused file was kept", c.Name, i+1)
			}
			got := map[string]any{}
			text := strings.NewReplacer(letters...).Replace(rec.Body.String())
			if strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
				if err := json.Unmarshal([]byte(text), &got); err != nil {
					t.Fatalf("%s, step %d: %v", c.Name, i+1, err)
				}
			}
			got["status"] = float64(rec.Code)
			if s.Do == "GET /v1/things" && rec.Code == 200 {
				var l struct {
					Things []Thing
					Places []Place
				}
				json.Unmarshal(rec.Body.Bytes(), &l)
				got["ids"], got["places"] = as[any](ids(l.Things)), as[any](PlaceOrder(l.Places))
			}
			holds(t, fmt.Sprintf("%s, step %d", c.Name, i+1), got, as[any](s.Expect))
		}
	}
}

// pairsBack is letters turned round, quoted or in a path: from the cases' letter to the real SHA-256.
func pairsBack(letters []string) []string {
	var out []string
	for i := 0; i < len(letters); i += 2 {
		sha, l := letters[i], letters[i+1]
		out = append(out, `"sha256": "`+l+`"`, `"sha256": "`+sha+`"`, "/files/"+l, "/files/"+sha)
	}
	return append(out, `"sha256": "B"`, `"sha256": "`+strings.Repeat("b", 64)+`"`)
}

func (f *fixture) kept() []string {
	es, _ := os.ReadDir(f.m.files)
	out := []string{}
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func TestListVersion(t *testing.T) {
	f := newFixture(t)
	first := f.do("GET", "/v1/things", "")
	again := func(tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/v1/things", nil)
		r.Header.Set("If-None-Match", tag)
		return f.send(r)
	}
	tag := first.Header().Get("ETag")
	var l struct{ Version string }
	json.Unmarshal(first.Body.Bytes(), &l)
	if tag == "" || tag != `"`+l.Version+`"` {
		t.Fatalf("ETag %s, version %s", tag, l.Version)
	}
	if rec := again(tag); rec.Code != 304 || rec.Body.Len() != 0 {
		t.Fatalf("the same version: %d, %d bytes", rec.Code, rec.Body.Len())
	}
	f.do("PUT", "/v1/things/t1", `{"name":"Lamp"}`)
	if rec := again(tag); rec.Code != 200 || rec.Header().Get("ETag") == tag {
		t.Fatalf("after an add: %d %s", rec.Code, rec.Header().Get("ETag"))
	}
}

// Every error is JSON and repeats nothing that was sent.
func TestErrorsSayNothingBack(t *testing.T) {
	f := newFixture(t)
	f.do("PUT", "/v1/things/t1", `{"name":"Lamp"}`)
	for _, c := range []struct {
		method, path, body string
		status             int
		want               string
	}{
		{"PUT", "/v1/things/t2", `{"name":"SECRET"`, 400, `{"error":"bad-json"}`},
		{"PUT", "/v1/things/t2", `["SECRET"]`, 400, `{"error":"bad-json"}`},
		{"PUT", "/v1/things/t2", `null`, 400, `{"error":"bad-json"}`},
		{"PUT", "/v1/things/t2", `{"name":"` + strings.Repeat("SECRET", 12000) + `"}`, 413, `{"error":"too-big"}`},
		{"PUT", "/v1/things/SEC.RET", `{"name":"Lamp"}`, 422, `{"error":"field","field":"id"}`},
		{"PATCH", "/v1/things/t1", `{"v":1,"set":["SECRET"]}`, 422, `{"error":"field","field":"set"}`},
		{"PATCH", "/v1/things/t1", `{"v":1.5,"set":{}}`, 422, `{"error":"field","field":"v"}`},
		{"PATCH", "/v1/things/t9", `{"SECRET":`, 400, `{"error":"bad-json"}`},
		{"POST", "/v1/things/t1/files", `SECRET`, 400, `{"error":"bad-json"}`},
		{"GET", "/v1/things/t1/files/..%2F..%2Fsync.db", ``, 404, `{"error":"not-found"}`},
	} {
		rec := f.do(c.method, c.path, c.body)
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != c.status || got != c.want || rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s %s: %d %s, want %d %s", c.method, c.path, rec.Code, got, c.status, c.want)
		}
	}
}

func TestFiles(t *testing.T) {
	f := newFixture(t)
	f.do("PUT", "/v1/things/t1", `{"name":"Lamp"}`)
	post := func(kind, name string, data []byte) *httptest.ResponseRecorder {
		return f.send(form("/v1/things/t1/files", kind, name, data))
	}
	get := func(n int, query string) *httptest.ResponseRecorder {
		st, _ := f.m.load()
		return f.do("GET", "/v1/things/t1/files/"+st.things[0].Files[n].SHA256+query, "")
	}

	// Left half red, right half clear: small, the clear half is white.
	img := image.NewNRGBA(image.Rect(0, 0, 1000, 500))
	for y := range 500 {
		for x := range 500 {
			img.Set(x, y, color.NRGBA{200, 0, 0, 255})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	if rec := post("photo", "lamp.png", b.Bytes()); rec.Code != 201 {
		t.Fatalf("photo: %d %s", rec.Code, rec.Body)
	}
	for range 2 { // made once, then kept
		rec := get(0, "?size=small")
		small, err := jpeg.Decode(rec.Body)
		if err != nil || small.Bounds().Dx() != 320 || small.Bounds().Dy() != 160 {
			t.Fatalf("small picture: %d, %v", rec.Code, err)
		}
		if r, g, _, _ := small.At(40, 80).RGBA(); r>>8 < 180 || g>>8 > 20 {
			t.Errorf("left half is %d, %d; want red", r>>8, g>>8)
		}
		if r, g, _, _ := small.At(280, 80).RGBA(); r>>8 < 245 || g>>8 < 245 {
			t.Errorf("clear half is %d, %d; want white", r>>8, g>>8)
		}
	}
	rec := get(0, "")
	h := rec.Header()
	if !bytes.Equal(rec.Body.Bytes(), b.Bytes()) || h.Get("X-Content-Type-Options") != "nosniff" ||
		h.Get("Cache-Control") != "private, max-age=31536000, immutable" || !strings.HasPrefix(h.Get("Content-Disposition"), "inline") {
		t.Errorf("picture headers: %v", h)
	}
	post("receipt", "bill.pdf", []byte("%PDF-1.7 bill"))
	if h := get(1, "").Header(); !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") {
		t.Errorf("a PDF is not an attachment: %v", h)
	}

	kept := len(f.kept())
	// Only the first bytes say how large a picture is, so a header is enough to be refused.
	var huge bytes.Buffer
	png.Encode(&huge, image.NewPaletted(image.Rect(0, 0, 4097, 1), color.Palette{color.Black}))
	for _, c := range []struct {
		name, kind string
		data       []byte
		want       int
	}{
		{"a picture too wide", "photo", huge.Bytes(), 413},
		{"a file that only starts like a picture", "photo", []byte("\xff\xd8\xff\xe0 no picture"), 415},
		{"another kind", "video", b.Bytes(), 415},
		{"WebP", "photo", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), 415},
	} {
		if rec := post(c.kind, "x", c.data); rec.Code != c.want || len(f.kept()) != kept {
			t.Errorf("%s: %d, %d files kept; want %d and %d", c.name, rec.Code, len(f.kept()), c.want, kept)
		}
	}

	for i := 2; i < 40; i++ {
		if rec := post("paper", "p", fmt.Appendf(nil, "%%PDF-1.7 %d", i)); rec.Code != 201 {
			t.Fatalf("file %d: %d", i+1, rec.Code)
		}
	}
	if rec := post("paper", "p", []byte("%PDF-1.7 one more")); rec.Code != 422 || len(f.kept()) != 40 {
		t.Errorf("the 41st file: %d, %d kept", rec.Code, len(f.kept()))
	}
	if rec := post("receipt", "p", []byte("%PDF-1.7 bill")); rec.Code != 200 {
		t.Errorf("one it has already, at 40: %d", rec.Code)
	}
}

// The hub's rows become exactly the things of contract/search.
func TestSearchRows(t *testing.T) {
	raw, err := os.ReadFile("../../contract/search/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Items       []search.Doc
		ThingPlaces []Place
		ThingRows   []struct {
			ID        string
			UpdatedAt int64
			Row       map[string]any
		}
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	var cs []store.Change
	for _, r := range c.ThingRows {
		r.Row["id"] = r.ID
		b, _ := json.Marshal(r.Row)
		cs = append(cs, store.Change{Table: tblThings, ID: r.ID, UpdatedAt: r.UpdatedAt, DeviceID: hubDevice, Data: b})
	}
	for _, p := range c.ThingPlaces {
		if roomNo(p.ID) < 0 {
			b, _ := json.Marshal(p)
			cs = append(cs, store.Change{Table: tblPlaces, ID: p.ID, UpdatedAt: 1, DeviceID: hubDevice, Data: b})
		}
	}
	if _, err := f.m.s.Add(cs); err != nil {
		t.Fatal(err)
	}
	got, err := f.m.SearchSource().Load(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.DeleteFunc(c.Items, func(d search.Doc) bool { return d.Group != "things" })
	for i := range want {
		want[i].Table = tblThings
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if k := slices.Sorted(maps.Keys(got[0].Fields)); !slices.Equal(k, []string{"maker", "model", "place", "serial", "tags"}) {
		t.Errorf("searched fields: %v", k)
	}
}

// VG1: a receipt that was shared goes onto a thing with its warranty, both or neither.
func TestKeepShared(t *testing.T) {
	f := newFixture(t)
	f.do("PUT", "/v1/things/t1", `{"name":"Kettle"}`)
	f.do("PUT", "/v1/things/gone", `{"name":"Old"}`)
	if err := os.MkdirAll(f.m.files, 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(name string, data []byte) share.Kept {
		if err := os.WriteFile(filepath.Join(f.m.files, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
		return share.Kept{SHA: name, Name: name + ".pdf"}
	}
	bill, page := put("aa", []byte("%PDF-1.7 bill")), put("bb", []byte("<!DOCTYPE html>"))
	set := map[string]any{"warranty": "2028-12-24", "boughtOn": "2026-12-24", "price": 9039.0, "shop": "Kettle shop"}
	thing := func() Thing {
		t.Helper()
		st, err := f.m.load()
		if err != nil {
			t.Fatal(err)
		}
		x, _ := st.find(f.who, "t1")
		return x
	}
	was := thing()
	for _, c := range []struct {
		name, id string
		who      Caller
		k        share.Kept
		set      map[string]any
		want     string
	}{
		{"a device of the house", "t1", Caller{Key: "device", People: 1}, bill, set, "may not open"},
		{"a field no receipt fills", "t1", f.who, bill, map[string]any{"name": "x"}, "fills in"},
		{"a day that is none", "t1", f.who, bill, map[string]any{"warranty": "soon"}, "warranty"},
		{"a file no thing takes", "t1", f.who, page, set, "JPEG"},
		{"no such thing", "t9", f.who, bill, set, "not there"},
	} {
		if err := f.m.KeepShared(c.who, c.id, c.k, c.set); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if !reflect.DeepEqual(was, thing()) {
		t.Errorf("a refusal changed the thing: %+v", thing())
	}
	for range 2 { // a lost answer, sent again
		if err := f.m.KeepShared(f.who, "t1", bill, set); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(thing())
	var got map[string]any
	_ = json.Unmarshal(b, &got)
	holds(t, "thing", got, map[string]any{"warranty": "2028-12-24", "boughtOn": "2026-12-24", "price": 9039.0, "shop": "Kettle shop"})
	if fs := thing().Files; len(fs) != 1 || fs[0].Kind != "receipt" || fs[0].SHA256 != "aa" || fs[0].Name != "aa.pdf" {
		t.Errorf("files: %+v", fs)
	}
}
