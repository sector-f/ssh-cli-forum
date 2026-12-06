package tui

import (
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestWorldCommandScopes(t *testing.T) {
	root := rootNode()
	chat := &pathNode{name: "chat", object: roomObject{id: service.WorldCommonsID}, parent: root}
	items := &pathNode{name: "items", object: itemsDirectory{roomID: service.WorldCommonsID}, parent: chat}

	for name, location := range map[string]*pathNode{"room": chat, "items": items} {
		m := &sessionModel{user: service.User{Role: service.RoleMember}, location: location}
		names := commandNamesForContext(m)
		for _, want := range []string{"look", "say", "place-item", "describe", "examine", "remove-item"} {
			if !contains(names, want) {
				t.Errorf("%s commands are missing %q: %v", name, want, names)
			}
		}
	}

	atRoot := commandNamesForContext(&sessionModel{user: service.User{Role: service.RoleMember}, location: root})
	for _, gone := range []string{"look", "say", "create-room", "go", "create-door"} {
		if contains(atRoot, gone) {
			t.Errorf("root unexpectedly exposes %q: %v", gone, atRoot)
		}
	}
	if items.Path() != "/chat/items" {
		t.Fatalf("unexpected items path: %s", items.Path())
	}
}

func TestChatAndPersonalRoomsResolveToRoomObjects(t *testing.T) {
	f := newTestForum(t, "alice")
	admin := f.model("admin")
	fs := admin.filesystem()
	aliceRoom, err := admin.session.UserRoom(admin.ctx, "alice")
	check(t, err)

	chat, err := fs.Resolve(fs.root, "/chat")
	check(t, err)
	if room, ok := chat.object.(roomObject); !ok || room.id != service.WorldCommonsID {
		t.Fatalf("/chat resolved to %#v, want the commons", chat.object)
	}

	personal, err := fs.Resolve(fs.root, "/users/alice/room")
	check(t, err)
	if room, ok := personal.object.(roomObject); !ok || room.id != aliceRoom.ID {
		t.Fatalf("/users/alice/room resolved to %#v, want room %d", personal.object, aliceRoom.ID)
	}

	entries, err := childEntries(fs, rootDirectory{})
	check(t, err)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.name)
	}
	if strings.Join(names, " ") != "boards users chat self" {
		t.Fatalf("root lists %v, want boards users chat self", names)
	}
}

func TestRoomDisplayShowsTitleDescriptionItemsAndPeople(t *testing.T) {
	f := newTestForum(t, "alice")
	alice := f.model("alice")
	room, err := alice.session.UserRoom(alice.ctx, "alice")
	check(t, err)
	check(t, f.store.UpdateWorldRoomDescription(alice.ctx, room.ID, "A cosy room."))

	content, err := roomObject{id: room.ID}.Display(alice.filesystem())
	check(t, err)
	for _, want := range []string{"alice's room", "A cosy room.", "Items:", "People:"} {
		if !strings.Contains(content, want) {
			t.Errorf("look output is missing %q:\n%s", want, content)
		}
	}
}
