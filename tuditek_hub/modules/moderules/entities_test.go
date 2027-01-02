package moderules

import (
	"reflect"
	"strings"
	"testing"
)

// VF13 (tvha-002): Sleep pointed at a scene that no longer exists, and nothing said so.
func TestSleepSetsTheBedroom(t *testing.T) {
	if !strings.Contains(string(modesJSON), `"scene.bedroom_bedroom_night_time"`) {
		t.Fatal("Sleep does not turn on the bedroom's night time scene")
	}
}

func TestMissingEntities(t *testing.T) {
	// Every id the modes name, less the bedroom scene; a domain Home Assistant has not loaded yet is not judged.
	have := []string{}
	for _, id := range named() {
		if id != "scene.bedroom_bedroom_night_time" && !strings.HasPrefix(id, "media_player.") {
			have = append(have, id)
		}
	}
	if got, want := missing(have), []string{"scene.bedroom_bedroom_night_time"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("missing = %v, want %v", got, want)
	}
}
