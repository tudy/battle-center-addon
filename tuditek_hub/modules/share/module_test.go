package share

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/tudy/tuditek-hub/core/store"
)

type cases struct {
	ExtractURL []struct {
		Name, Text string
		Expect     *string
	} `json:"extractUrl"`
	CleanURL []struct {
		Name, URL string
		Expect    *string
	} `json:"cleanUrl"`
	Route []struct {
		Name   string
		Boards []string
		Share  struct {
			Kind, Text, Subject, URL, FileName string
		}
		Expect any `json:"expect"`
	} `json:"route"`
	Magnet []struct {
		Name, Text string
		Expect     any
	}
	Targets []struct {
		Name string
		What What
		Home struct {
			Me struct{ Device, Person string }
			Home
		}
		Expect any
	}
	Receipt []struct {
		Name, Today, Words string
		Expect             any
	}
}

// orNil turns "" into nil, the contract's null.
func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// The contract's cases, shared with contract/share/check.mjs.
func TestContractCases(t *testing.T) {
	raw, err := os.ReadFile("../../contract/share/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c cases
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	for _, k := range c.ExtractURL {
		if got := orNil(ExtractURL(k.Text)); !reflect.DeepEqual(got, nilOr(k.Expect)) {
			t.Errorf("extractUrl %q: got %v", k.Name, got)
		}
	}
	for _, k := range c.CleanURL {
		if got := orNil(CleanURL(k.URL)); !reflect.DeepEqual(got, nilOr(k.Expect)) {
			t.Errorf("cleanUrl %q: got %v", k.Name, got)
		}
	}
	for _, k := range c.Route {
		in := Input{Kind: k.Share.Kind, Text: k.Share.Text, Subject: k.Share.Subject, URL: k.Share.URL, FileName: k.Share.FileName}
		got := jsonOf(t, Route(in, k.Boards))
		if !reflect.DeepEqual(got, k.Expect) {
			t.Errorf("route %q:\n got  %v\n want %v", k.Name, got, k.Expect)
		}
	}
	for _, k := range c.Magnet {
		var got any
		if m := FindMagnet(k.Text); m != nil {
			got = map[string]any{"link": m.Link, "hash": m.Hash, "name": m.Name, "size": float64(m.Size)}
		}
		if !reflect.DeepEqual(got, k.Expect) {
			t.Errorf("magnet %q:\n got  %v\n want %v", k.Name, got, k.Expect)
		}
	}
	for _, k := range c.Targets {
		h := k.Home.Home
		h.Me = Caller{Device: k.Home.Me.Device, Person: k.Home.Me.Person}
		if got := jsonOf(t, map[string]any{"l": Targets(k.What, h)}).(map[string]any)["l"]; !reflect.DeepEqual(got, k.Expect) {
			t.Errorf("targets %q:\n got  %v\n want %v", k.Name, got, k.Expect)
		}
	}
	for _, k := range c.Receipt {
		if got := jsonOf(t, ReadReceipt(k.Words, k.Today)); !reflect.DeepEqual(got, k.Expect) {
			t.Errorf("receipt %q:\n got  %v\n want %v", k.Name, got, k.Expect)
		}
	}
	if len(c.Magnet)*len(c.Targets)*len(c.Receipt) == 0 {
		t.Error("the cases of Send to are not read")
	}
}

func nilOr(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func jsonOf(t *testing.T, v any) any {
	t.Helper()
	b, _ := json.Marshal(v)
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// fixture is a hub with one owner, "tudy", and a device. The Who func sees every request as that device.
type fixture struct {
	s   *store.Store
	mux *http.ServeMux
	a   *api
}

func newFixture(t *testing.T, addRow RowAdder) fixture {
	t.Helper()
	s, err := store.OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	who := func(r *http.Request) Caller {
		if r.Header.Get("X-Who") == "other" {
			return Caller{Person: "other", Device: "d2"}
		}
		return Caller{Person: "tudy", Device: "d1"}
	}
	a := newAPI(s, who, t.TempDir(), addRow, Ways{})
	mux := http.NewServeMux()
	a.register(mux)
	return fixture{s: s, mux: mux, a: a}
}

func (f fixture) do(t *testing.T, method, path, ctype string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	return rec
}

func (f fixture) postJSON(t *testing.T, body string) map[string]any {
	t.Helper()
	rec := f.do(t, "POST", "/v1/share", "application/json", []byte(body))
	if rec.Code != 200 {
		t.Fatalf("POST /v1/share: %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func TestFilingIsOnceAndKeepsFirstFiledAs(t *testing.T) {
	f := newFixture(t, nil)
	sent := f.postJSON(t, `{"kind":"text","text":"Call the dentist about the crown"}`)
	id := sent["id"].(string)
	body := []byte(`{"target":{"type":"task"},"fields":{"title":"Call the dentist about the crown"}}`)
	first := f.do(t, "POST", "/v1/share/"+id+"/file", "application/json", body)
	again := f.do(t, "POST", "/v1/share/"+id+"/file", "application/json", body)
	if first.Code != 200 || again.Code != 200 {
		t.Fatalf("file: %d and %d", first.Code, again.Code)
	}
	if first.Body.String() != again.Body.String() {
		t.Errorf("second filing changed the answer:\n%s\n%s", first.Body, again.Body)
	}
	tasks, _ := f.s.Tasks()
	if len(tasks) != 1 {
		t.Errorf("want one task row, got %d", len(tasks))
	}
}

func TestBoardFilingNeedsARowCall(t *testing.T) {
	f := newFixture(t, nil)
	sent := f.postJSON(t, `{"kind":"link","text":"https://www.bestbuy.ca/en-ca/product/sony/1"}`)
	rec := f.do(t, "POST", "/v1/share/"+sent["id"].(string)+"/file", "application/json",
		[]byte(`{"target":{"type":"board","board":"wishlist"},"fields":{"name":"Sony"}}`))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "no call to add a row") {
		t.Errorf("want 422 naming the missing call, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestOtherOwnerCannotSeeOrFile(t *testing.T) {
	f := newFixture(t, nil)
	sent := f.postJSON(t, `{"kind":"text","text":"private note line"}`)
	req := httptest.NewRequest("POST", "/v1/share/"+sent["id"].(string)+"/dismiss", nil)
	req.Header.Set("X-Who", "other")
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("other owner dismissed a share: %d", rec.Code)
	}
}

func TestWaitingListIsNewestFirst(t *testing.T) {
	f := newFixture(t, nil)
	f.postJSON(t, `{"kind":"text","text":"first thing"}`)
	f.postJSON(t, `{"kind":"text","text":"second thing"}`)
	rec := f.do(t, "GET", "/v1/share?status=waiting", "", nil)
	var got []Share
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got) != 2 {
		t.Fatalf("want 2 waiting shares, got %d (%v)", len(got), err)
	}
	if got[0].Text != "second thing" || !got[0].Untrusted {
		t.Errorf("want newest first and untrusted, got %+v", got[0])
	}
}

func TestSharingRefusesEmptyAndBadKind(t *testing.T) {
	f := newFixture(t, nil)
	if rec := f.do(t, "POST", "/v1/share", "application/json", []byte(`{"kind":"text"}`)); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("empty share: %d", rec.Code)
	}
	if rec := f.do(t, "POST", "/v1/share", "application/json", []byte(`{"kind":"image","text":"x"}`)); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad kind: %d", rec.Code)
	}
}

func TestRateLimitIsPerHour(t *testing.T) {
	f := newFixture(t, nil)
	f.a.perHour = 2
	for i := 0; i < 2; i++ {
		f.postJSON(t, `{"kind":"text","text":"a"}`)
	}
	rec := f.do(t, "POST", "/v1/share", "application/json", []byte(`{"kind":"text","text":"a"}`))
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("third share in the hour: %d", rec.Code)
	}
}

func TestFileTooLargeIs413(t *testing.T) {
	f := newFixture(t, nil)
	f.a.limit = 10
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, _ := mw.CreateFormFile("file", "big.bin")
	part.Write(bytes.Repeat([]byte("x"), 100))
	mw.Close()
	rec := f.do(t, "POST", "/v1/share", mw.FormDataContentType(), buf.Bytes())
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("want 413, got %d %s", rec.Code, rec.Body.String())
	}
}

// A shared link is never fetched: the server behind it sees no request, however the share is filed.
func TestSharedLinkIsNeverFetched(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	f := newFixture(t, nil)
	sent := f.postJSON(t, `{"kind":"link","text":"read this `+srv.URL+`/story"}`)
	f.do(t, "POST", "/v1/share/"+sent["id"].(string)+"/file", "application/json",
		[]byte(`{"target":{"type":"note"},"fields":{"title":"read this","link":"`+srv.URL+`/story"}}`))
	if hits != 0 {
		t.Errorf("the hub fetched a shared link %d times", hits)
	}
}

// A picture is served inline to its owner; anything else as an attachment, always nosniff.
func TestFilesServedToOwnerOnly(t *testing.T) {
	f := newFixture(t, nil)
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 64)...)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, _ := mw.CreateFormFile("file", "pic.png")
	part.Write(png)
	mw.Close()
	up := f.do(t, "POST", "/v1/share", mw.FormDataContentType(), buf.Bytes())
	if up.Code != 200 {
		t.Fatalf("upload: %d %s", up.Code, up.Body.String())
	}
	var sent struct {
		Suggestion Suggestion `json:"suggestion"`
	}
	_ = json.Unmarshal(up.Body.Bytes(), &sent)
	shares, _ := live[Share](f.s, tblShares)
	sha := strings.TrimPrefix(*shares[0].V.FileRef, "sha256:")

	rec := f.do(t, "GET", "/v1/files/"+sha, "", nil)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" ||
		!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("owner picture: %d %v", rec.Code, rec.Header())
	}
	req := httptest.NewRequest("GET", "/v1/files/"+sha, nil)
	req.Header.Set("X-Who", "other")
	other := httptest.NewRecorder()
	f.mux.ServeHTTP(other, req)
	if other.Code != http.StatusNotFound {
		t.Errorf("other owner read a file: %d", other.Code)
	}
	if rec := f.do(t, "GET", "/v1/files/not-a-hash", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("bad hash path: %d", rec.Code)
	}
}
