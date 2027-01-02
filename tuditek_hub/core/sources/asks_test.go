package sources

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/search"
)

// filesHub is a hub with a PC that has sent its cards, and the search with the PC's files as its last group.
func filesHub(t *testing.T, v search.Viewer) (*http.ServeMux, *Sources) {
	t.Helper()
	mux, m := deviceHub(t, time.Now())
	m.now = time.Now
	search.Routes(mux, search.New(m.s, m.f), func(*http.Request) search.Viewer { return v }, m.Files)
	if w := keyed(mux, pcKey, "POST", "/v1/sources/pc/cards", `{"name":"PC","cards":[]}`); w.Code != http.StatusNoContent {
		t.Fatalf("cards: %d %s", w.Code, w.Body)
	}
	return mux, m
}

// pcAnswers is the PC: it listens once and answers; it gives what it was asked.
func pcAnswers(mux *http.ServeMux, body string) chan ask {
	heard := make(chan ask, 1)
	go func() {
		var a ask
		json.Unmarshal(keyed(mux, pcKey, "GET", "/v1/pc/asks?device=pc&wait=3", "").Body.Bytes(), &a)
		if a.ID != "" && body != "" {
			keyed(mux, pcKey, "POST", "/v1/pc/asks/"+a.ID, body)
		}
		heard <- a
	}()
	return heard
}

func listening(t *testing.T, m *Sources) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		m.mu.Lock()
		up := !m.ears.IsZero()
		m.mu.Unlock()
		if up {
			return
		}
	}
	t.Fatal("the PC never listened")
}

const harbour = `{"total":7,"files":[{"path":"D:/Work/harbour.mp4","name":"harbour.mp4","where":"D:, Work","at":1765900060000},{"path":"E:/harbour","name":"harbour","where":"E:","at":1}]}`

func TestASearchFindsFilesOnThePC(t *testing.T) {
	mux, m := filesHub(t, search.Viewer{Viewer: "tudy", Sole: true})
	heard := pcAnswers(mux, harbour)
	listening(t, m)
	w := keyed(mux, phoneKey, "GET", "/v1/search?q=harbour&limit=1", "")
	if a := <-heard; a.Q != "harbour" || a.Limit != 1 {
		t.Errorf("the PC was asked %+v", a)
	}
	var got struct {
		Groups []struct {
			Group string
			Total int
			Items []struct {
				ID, Table, Title, Subtitle, Open string
				At                               int64
				Untrusted                        bool
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Groups) != 1 || got.Groups[0].Group != "files" || got.Groups[0].Total != 7 || len(got.Groups[0].Items) != 1 {
		t.Fatalf("got %s", w.Body)
	}
	if i := got.Groups[0].Items[0]; i.ID != "D:/Work/harbour.mp4" || i.Table != "pc_files" || i.Title != "harbour.mp4" || i.Subtitle != "D:, Work" || i.Open != "" || !i.Untrusted || i.At != 1765900060000 {
		t.Errorf("item %+v", i)
	}
}

func TestASearchNeverWaitsForAPCThatIsNotThere(t *testing.T) {
	mux, m := filesHub(t, search.Viewer{All: true})
	quick := func(what string, most time.Duration) {
		t.Helper()
		at := time.Now()
		if w := keyed(mux, phoneKey, "GET", "/v1/search?q=harbour", ""); !strings.Contains(w.Body.String(), `"groups":[]`) {
			t.Errorf("%s: %s", what, w.Body)
		}
		if took := time.Since(at); took > most {
			t.Errorf("%s: the search took %v", what, took)
		}
	}
	quick("no PC", askWait/2)
	heard := pcAnswers(mux, "") // takes the question and falls asleep
	listening(t, m)
	quick("a PC that says nothing", askWait+askWait/2)
	late := <-heard
	if w := keyed(mux, pcKey, "POST", "/v1/pc/asks/"+late.ID, harbour); w.Code != http.StatusNotFound {
		t.Errorf("an answer that came too late: %d", w.Code)
	}
	if len(m.open) != 0 {
		t.Errorf("questions are left behind: %d", len(m.open))
	}
}

func TestWhoMayNotHearOrSeeFiles(t *testing.T) {
	for name, v := range map[string]search.Viewer{"a screen of the house": {All: true, House: true}, "one of more people": {Viewer: "sam"}} {
		mux, m := filesHub(t, v)
		heard := pcAnswers(mux, harbour)
		listening(t, m)
		if w := keyed(mux, phoneKey, "GET", "/v1/search?q=harbour", ""); !strings.Contains(w.Body.String(), `"groups":[]`) {
			t.Errorf("%s saw files: %s", name, w.Body)
		}
		m.asks <- &ask{ID: "end", back: make(chan answer, 1)} // lets the PC go
		<-heard
	}
	mux, _ := filesHub(t, search.Viewer{All: true})
	if w := keyed(mux, phoneKey, "GET", "/v1/pc/asks?device=pc&wait=0", ""); w.Code != http.StatusForbidden {
		t.Errorf("a phone listened for what is searched: %d", w.Code)
	}
	if w := keyed(mux, "a stranger", "GET", "/v1/pc/asks?device=pc&wait=0", ""); w.Code != http.StatusForbidden {
		t.Errorf("a stranger listened: %d", w.Code)
	}
	if w := keyed(mux, pcKey, "GET", "/v1/pc/asks?device=pc&wait=0", ""); w.Code != http.StatusNoContent {
		t.Errorf("nothing to ask: %d", w.Code)
	}
}

// "More" of another group is not for the PC, and words that hold nothing to search for are not either.
func TestThePCIsAskedOnlyWhenItsGroupIsWanted(t *testing.T) {
	mux, m := filesHub(t, search.Viewer{All: true})
	heard := pcAnswers(mux, harbour)
	listening(t, m)
	var w *httptest.ResponseRecorder
	for _, q := range []string{"q=harbour&group=tasks", "q=%20..%20"} {
		if w = keyed(mux, phoneKey, "GET", "/v1/search?"+q, ""); strings.Contains(w.Body.String(), "files") {
			t.Errorf("%s: %s", q, w.Body)
		}
	}
	if w = keyed(mux, phoneKey, "GET", "/v1/search?q=harbour&group=files&limit=50", ""); !strings.Contains(w.Body.String(), `"E:/harbour"`) {
		t.Errorf("more files: %s", w.Body)
	}
	if a := <-heard; a.Limit != 50 {
		t.Errorf("asked for %d", a.Limit)
	}
}
