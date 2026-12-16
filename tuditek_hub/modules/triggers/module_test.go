package triggers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
	"github.com/tudy/tuditek-hub/core/cards"
	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

// cases is contract/triggers/cases.json, the suite every copy of the rules passes.
type cases struct {
	Parse []struct {
		Name, Text string
		Expect     *string
	} `json:"parse"`
	URI []struct {
		Name, ID, Expect string
	} `json:"uri"`
	Valid []struct {
		Name    string
		Trigger Trigger
		Expect  *string
	} `json:"valid"`
	Tap []struct {
		Name      string
		Trigger   *Trigger
		Tap       Tap
		LastRunAt int64 `json:"lastRunAt"`
		Expect    json.RawMessage
	} `json:"tap"`
}

func loadCases(t *testing.T) cases {
	t.Helper()
	b, err := os.ReadFile("../../contract/triggers/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var c cases
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// norm turns any value into its generic JSON form, so a nil slice and an empty one compare the same way the
// contract's JSON does.
func norm(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestContractParseAndURI(t *testing.T) {
	c := loadCases(t)
	for _, x := range c.Parse {
		want := ""
		if x.Expect != nil {
			want = *x.Expect
		}
		if got := Parse(x.Text); got != want {
			t.Errorf("%s: Parse(%q) = %q, want %q", x.Name, x.Text, got, want)
		}
	}
	for _, x := range c.URI {
		if got := URI(x.ID); got != x.Expect {
			t.Errorf("%s: URI(%q) = %q, want %q", x.Name, x.ID, got, x.Expect)
		}
	}
}

func TestContractValid(t *testing.T) {
	for _, x := range loadCases(t).Valid {
		got := ""
		if err := Valid(x.Trigger); err != nil {
			got = err.Error()
		}
		want := ""
		if x.Expect != nil {
			want = *x.Expect
		}
		if got != want {
			t.Errorf("%s: Valid = %q, want %q", x.Name, got, want)
		}
	}
}

func TestContractTap(t *testing.T) {
	for _, x := range loadCases(t).Tap {
		got := norm(t, Decide(x.Trigger, x.Tap, x.LastRunAt))
		want := norm(t, x.Expect)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", x.Name, got, want)
		}
	}
}

// newHub opens a store with one sticker and a door whose mode.set counts its calls.
func newHub(t *testing.T) (*http.ServeMux, *int) {
	t.Helper()
	s, err := store.OpenStore(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	row := `{"name":"Bedside","actions":[{"kind":"mode.set","args":{"mode":"sleep"}}]}`
	if _, err := s.Add([]store.Change{{Table: table, ID: "bedx4k2q", UpdatedAt: 1, DeviceID: "hub", Data: json.RawMessage(row)}}); err != nil {
		t.Fatal(err)
	}
	reg := actions.NewRegistry()
	calls := new(int)
	reg.Register("mode.set", "hub", true, func(json.RawMessage) error { *calls++; return nil })
	mux := http.NewServeMux()
	door := actions.Routes(mux, s, reg)
	Routes(mux, s, door, feed.New(s, cards.NewRegistry()))
	return mux, calls
}

func post(t *testing.T, mux *http.ServeMux, path, body string) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s: %d %s", path, rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// A tap runs the sticker's hub action once; a second read inside 3 s is a duplicate; an unknown tag does nothing.
func TestTapRunsOnceThenDuplicate(t *testing.T) {
	mux, calls := newHub(t)
	issued := time.Now().UnixMilli()
	body := `{"issuedAt":` + itoa(issued) + `,"device":"phone"}`

	first := post(t, mux, "/v1/triggers/bedx4k2q", body)
	if first["status"] != "run" || *calls != 1 {
		t.Fatalf("first tap: status %v, mode.set calls %d; want run and 1", first["status"], *calls)
	}
	second := post(t, mux, "/v1/triggers/bedx4k2q", body)
	if second["status"] != "duplicate" || *calls != 1 {
		t.Fatalf("second tap: status %v, mode.set calls %d; want duplicate and 1", second["status"], *calls)
	}
	if unknown := post(t, mux, "/v1/triggers/nosuch22", body); unknown["status"] != "unknown" {
		t.Fatalf("unknown tag: status %v; want unknown", unknown["status"])
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
