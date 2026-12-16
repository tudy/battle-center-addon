package ha

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestAllowListThroughTheDoor: a phone key runs exact house services only; heating, scripts and the
// Dyson heater are desk only; entity, area and device ids in data are refused.
func TestAllowListThroughTheDoor(t *testing.T) {
	f, _, reg, _ := setup(t)
	srv := door(t, reg)
	now := time.Now().UnixMilli()

	cases := []struct{ name, args, status string }{
		{"light toggle passes", `{"domain":"light","service":"toggle","entityId":["light.kitchen"]}`, "done"},
		{"heat from a phone key is refused", `{"domain":"climate","service":"set_temperature","entityId":["climate.master_bedroom"],"data":{"temperature":21}}`, "refused"},
		{"dyson fan heater is desk only", `{"domain":"fan","service":"turn_on","entityId":["fan.master_bedroom"]}`, "refused"},
		{"script is desk only", `{"domain":"script","service":"turn_on","entityId":["script.morning"]}`, "refused"},
		{"service not on the list", `{"domain":"light","service":"reset","entityId":["light.kitchen"]}`, "refused"},
		{"entity_id in data is refused", `{"domain":"light","service":"turn_on","entityId":["light.kitchen"],"data":{"entity_id":"all"}}`, "refused"},
		{"area_id in data is refused", `{"domain":"light","service":"turn_on","entityId":["light.kitchen"],"data":{"area_id":"kitchen"}}`, "refused"},
		{"device_id in data is refused", `{"domain":"light","service":"turn_on","entityId":["light.kitchen"],"data":{"device_id":"abc"}}`, "refused"},
		{"floor_id in data is refused", `{"domain":"light","service":"turn_on","entityId":["light.kitchen"],"data":{"floor_id":"up"}}`, "refused"},
		{"label_id in data is refused", `{"domain":"light","service":"turn_on","entityId":["light.kitchen"],"data":{"label_id":"all"}}`, "refused"},
		{"all as entity is refused", `{"domain":"light","service":"turn_on","entityId":["all"]}`, "refused"},
	}
	for i, c := range cases {
		body := fmt.Sprintf(`{"key":"sc2-%d","kind":"ha.service","issuedAt":%s,"device":"tab","args":%s}`, i, itoa(now), c.args)
		r, err := http.Post(srv.URL+"/v1/actions", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if !strings.Contains(string(got), `"status":"`+c.status+`"`) {
			t.Fatalf("%s: result = %s, want status %s", c.name, got, c.status)
		}
	}

	// only the light toggle reached Home Assistant
	if len(f.calls) != 1 || !strings.Contains(f.calls[0], "POST /services/light/toggle") {
		t.Fatalf("calls = %q, want only the light toggle", f.calls)
	}
}
