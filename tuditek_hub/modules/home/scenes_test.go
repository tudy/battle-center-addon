package home

import (
	"testing"

	"github.com/tudy/tuditek-hub/core/ha/mirror"
)

// A scene with no friendly_name is named by its id and has no room when its id names none.
func TestSceneListFallbackName(t *testing.T) {
	got := sceneList([]mirror.Entity{{EntityID: "scene.hall_welcome", State: "scening", Attributes: map[string]any{}}})
	if len(got) != 1 || got[0].Name != "scene.hall_welcome" || got[0].Room != nil {
		t.Fatalf("got %+v", got)
	}
}

// No scenes gives an empty list, not null, so the snapshot serves [].
func TestSceneListEmpty(t *testing.T) {
	if got := sceneList(nil); got == nil || len(got) != 0 {
		t.Fatalf("got %#v", got)
	}
}
