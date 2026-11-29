package tui

import (
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestWorldCommandScopes(t *testing.T) {
	root := rootNode()
	world := &pathNode{name: "world", object: worldDirectory{}, parent: root}
	rooms := &pathNode{name: "rooms", object: roomsDirectory{}, parent: world}
	room := &pathNode{
		name:   "workshop",
		object: roomObject{room: service.WorldRoom{ID: 1, Slug: "workshop", Name: "Workshop"}},
		parent: rooms,
	}
	items := &pathNode{name: "items", object: itemsDirectory{room: service.WorldRoom{ID: 1, Slug: "workshop", Name: "Workshop"}}, parent: room}

	atWorld := &sessionModel{user: service.User{Role: service.RoleMember}, location: world}
	worldCommands := commandNamesForContext(atWorld)
	if !contains(worldCommands, "create-room") {
		t.Fatalf("/world commands are missing create-room: %v", worldCommands)
	}
	if contains(worldCommands, "look") || contains(worldCommands, "say") {
		t.Fatalf("/world exposes room-only commands: %v", worldCommands)
	}

	atRoom := &sessionModel{user: service.User{Role: service.RoleMember}, location: room}
	roomCommands := commandNamesForContext(atRoom)
	for _, name := range []string{"look", "say", "go", "create-door", "place-item"} {
		if !contains(roomCommands, name) {
			t.Errorf("room commands are missing %q: %v", name, roomCommands)
		}
	}
	if contains(roomCommands, "create-room") {
		t.Fatalf("room context unexpectedly exposes create-room: %v", roomCommands)
	}

	insideItems := &sessionModel{user: service.User{Role: service.RoleMember}, location: items}
	itemCommands := commandNamesForContext(insideItems)
	for _, name := range []string{"look", "say", "go", "place-item"} {
		if !contains(itemCommands, name) {
			t.Errorf("room commands were not inherited by /items: missing %q in %v", name, itemCommands)
		}
	}
	if !strings.Contains(items.Path(), "/world/rooms/workshop/items") {
		t.Fatalf("unexpected items path: %s", items.Path())
	}
}
