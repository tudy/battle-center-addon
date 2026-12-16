package ha

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestPhoneKeyRunsEverythingItCould: a phone key runs heating, a fan heater, a script and an area
// command, as it did before SC2 (undone by SC2b). Each must reach Home Assistant.
func TestPhoneKeyRunsEverythingItCould(t *testing.T) {
	f, _, reg, _ := setup(t)
	srv := door(t, reg)
	now := time.Now().UnixMilli()

	cases := []struct{ name, args, call string }{
		{"Ecobee heat", `{"domain":"climate","service":"set_temperature","entityId":["climate.ecobee"],"data":{"temperature":21}}`, "POST /services/climate/set_temperature"},
		{"Dyson fan heater on Auto", `{"domain":"fan","service":"turn_on","entityId":["fan.master_bedroom"],"data":{"preset_mode":"Auto"}}`, "POST /services/fan/turn_on"},
		{"script", `{"domain":"script","service":"turn_on","entityId":["script.morning"]}`, "POST /services/script/turn_on"},
		{"area off", `{"domain":"light","service":"turn_off","entityId":["light.kitchen"],"data":{"area_id":"kitchen"}}`, "POST /services/light/turn_off"},
	}
	for i, c := range cases {
		body := fmt.Sprintf(`{"key":"sc2b-%d","kind":"ha.service","issuedAt":%d,"device":"tab","args":%s}`, i, now, c.args)
		r, err := http.Post(srv.URL+"/v1/actions", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if !strings.Contains(string(got), `"status":"done"`) {
			t.Fatalf("%s: result = %s, want done", c.name, got)
		}
	}

	if len(f.calls) != len(cases) {
		t.Fatalf("calls = %q, want %d", f.calls, len(cases))
	}
	for i, c := range cases {
		if !strings.HasPrefix(f.calls[i], c.call) {
			t.Fatalf("%s: call = %q, want prefix %q", c.name, f.calls[i], c.call)
		}
	}
}
