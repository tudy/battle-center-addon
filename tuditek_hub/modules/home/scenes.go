package home

import "github.com/tudy/tuditek-hub/core/ha/mirror"

// sceneList is the scenes in the house snapshot: every scene.* entity, named by friendly_name (the id if there is
// none), its room worked out as the lights get it. entities must already be sorted by id.
func sceneList(entities []mirror.Entity) []Scene {
	out := []Scene{}
	for _, e := range entities {
		if dom(e.EntityID) != "scene" {
			continue
		}
		name := e.EntityID
		if s, ok := e.Attributes["friendly_name"].(string); ok {
			name = s
		}
		out = append(out, Scene{EntityID: e.EntityID, Name: name, Room: strp(roomOf(e.EntityID))})
	}
	return out
}
