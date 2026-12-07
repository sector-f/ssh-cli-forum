package shell

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestRoomCommandScopes(t *testing.T) {
	root := rootNode()
	chat := &pathNode{name: "chat", object: roomObject{id: service.ChatRoomID}, parent: root}
	m := &shell{user: service.User{Role: service.RoleMember}, location: chat}
	names := commandNamesForContext(m)
	for _, want := range []string{"look", "say", "place-item", "describe", "examine", "remove-item"} {
		if !contains(names, want) {
			t.Errorf("room commands are missing %q: %v", want, names)
		}
	}

	atRoot := commandNamesForContext(&shell{user: service.User{Role: service.RoleMember}, location: root})
	for _, gone := range []string{"look", "say", "create-room", "go", "create-door"} {
		if contains(atRoot, gone) {
			t.Errorf("root unexpectedly exposes %q: %v", gone, atRoot)
		}
	}
}

func TestChatAndPersonalRoomsResolveToRoomObjects(t *testing.T) {
	f := newTestForum(t, "alice")
	admin := f.model("admin")
	fs := admin.filesystem()
	aliceRoom, err := admin.session.UserRoom(context.Background(), "alice")
	check(t, err)

	chat, err := fs.Resolve(context.Background(),fs.root, "/chat")
	check(t, err)
	if room, ok := chat.object.(roomObject); !ok || room.id != service.ChatRoomID {
		t.Fatalf("/chat resolved to %#v, want the chat room", chat.object)
	}

	personal, err := fs.Resolve(context.Background(),fs.root, "/users/alice/room")
	check(t, err)
	if room, ok := personal.object.(roomObject); !ok || room.id != aliceRoom.ID {
		t.Fatalf("/users/alice/room resolved to %#v, want room %d", personal.object, aliceRoom.ID)
	}

	entries, err := rootDirectory{}.ReadDir(context.Background(), fs)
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
	room, err := alice.session.UserRoom(context.Background(), "alice")
	check(t, err)
	check(t, f.store.UpdateRoomDescription(context.Background(), room.ID, "A cosy room."))

	content, err := roomObject{id: room.ID}.Display(context.Background(), alice.filesystem())
	check(t, err)
	for _, want := range []string{"alice's room", "A cosy room.", "Items:", "People:"} {
		if !strings.Contains(content, want) {
			t.Errorf("look output is missing %q:\n%s", want, content)
		}
	}
}

func TestLookListsItemsWithTheNamesToTypeForThem(t *testing.T) {
	f := newTestForum(t, "alice")
	alice := f.model("alice")
	run(alice, "cd /self/room")
	run(alice, `place-item "strange device" A device with unfamiliar markings.`)
	run(alice, "place-item lamp A lamp.")

	look := run(alice, "look")
	for _, want := range []string{"strange device (strange-device)", "\n  lamp\n"} {
		if !strings.Contains(look, want) {
			t.Errorf("look is missing %q:\n%s", want, look)
		}
	}
	if got := run(alice, "examine strange-device"); !strings.Contains(got, "A device with unfamiliar markings.") {
		t.Errorf("examine by slug printed %q", got)
	}
	if got := run(alice, "remove-item strange-device"); got != "Item removed." {
		t.Errorf("remove-item by slug printed %q", got)
	}
}

func TestExamineAndRemoveItemCompleteTheRoomsItemSlugs(t *testing.T) {
	f := newTestForum(t, "alice")
	alice := f.model("alice")
	run(alice, "cd /self/room")
	run(alice, `place-item "strange device" A device.`)
	run(alice, "place-item lamp A lamp.")

	for _, command := range []string{"examine", "remove-item"} {
		got := candidateNames(alice.completionOptions(context.Background(),[]string{command}, ""))
		if want := []string{"lamp", "strange-device"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s completion = %v, want %v", command, got, want)
		}
	}
	run(alice, "cd /")
	if got := candidateNames(alice.completionOptions(context.Background(),[]string{"examine"}, "")); len(got) != 0 {
		t.Errorf("examine completed %v outside a room", got)
	}
}

func TestRoomsAreLeaves(t *testing.T) {
	alice := newTestForum(t, "alice").model("alice")
	if got := run(alice, "cd /chat/items"); !strings.Contains(got, "not a directory") {
		t.Errorf("cd below a room printed %q, want ENOTDIR", got)
	}
	if got := run(alice, "ls /chat"); !strings.Contains(got, "not a directory") {
		t.Errorf("ls of a room printed %q, want ENOTDIR", got)
	}
}

func TestLookLeavesOutPermissionsAndShowKeepsThem(t *testing.T) {
	alice := newTestForum(t, "alice").model("alice")
	run(alice, "cd /self/room")
	if got := run(alice, "look"); strings.Contains(got, "Who may") {
		t.Errorf("look shows permission lines:\n%s", got)
	}
	if got := run(alice, "show"); !strings.Contains(got, "Who may enter this room: everyone.") {
		t.Errorf("show on a room is missing its permissions:\n%s", got)
	}
}
