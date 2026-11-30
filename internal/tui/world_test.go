package tui

import (
	"context"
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
	world := &testWorldAccess{userRoom: service.WorldRoom{ID: 5, OwnerID: 2, Owner: "alice"}}
	users := &testUserSession{profiles: []service.UserProfile{{Username: "alice"}}}
	fs := virtualFilesystem{model: &sessionModel{ctx: context.Background(), world: world, users: users}, root: rootNode()}

	chat, err := fs.Resolve(fs.root, "/chat")
	if err != nil {
		t.Fatal(err)
	}
	if room, ok := chat.object.(roomObject); !ok || room.id != service.WorldCommonsID {
		t.Fatalf("/chat resolved to %#v, want the commons", chat.object)
	}

	personal, err := fs.Resolve(fs.root, "/users/alice/room")
	if err != nil {
		t.Fatal(err)
	}
	if room, ok := personal.object.(roomObject); !ok || room.id != 5 {
		t.Fatalf("/users/alice/room resolved to %#v, want room 5", personal.object)
	}

	entries, err := childEntries(fs, rootDirectory{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.name)
	}
	if strings.Join(names, " ") != "boards users chat self" {
		t.Fatalf("root lists %v, want boards users chat self", names)
	}
}

func TestRoomDisplayShowsTitleDescriptionItemsAndPeople(t *testing.T) {
	world := &testWorldAccess{room: service.WorldRoom{ID: 5, OwnerID: 2, Owner: "alice", Description: "A cosy room."}}
	fs := virtualFilesystem{model: &sessionModel{ctx: context.Background(), world: world}}
	content, err := roomObject{id: 5}.Display(fs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"alice's room", "A cosy room.", "Items:", "People:"} {
		if !strings.Contains(content, want) {
			t.Errorf("look output is missing %q:\n%s", want, content)
		}
	}
}
