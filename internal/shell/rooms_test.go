package shell

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestRoomDisplayShowsTitleDescriptionItemsAndPeople(t *testing.T) {
	f := newTestForum(t, "alice")
	alice := f.model("alice")
	room, err := alice.session.UserRoom(context.Background(), "alice")
	check(t, err)
	check(t, f.store.UpdateRoomDescription(context.Background(), room.ID, "A cosy room."))

	content, err := roomObject{id: room.ID}.Display(context.Background(), alice.fs)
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

func TestExamineSaysWhoPlacedAnItemAndWhen(t *testing.T) {
	alice := newTestForum(t, "alice").model("alice")
	run(alice, "cd /self/room")
	run(alice, "place-item lamp A lamp.")
	if got, want := run(alice, "examine lamp"), "Placed by alice, just now."; !strings.Contains(got, want) {
		t.Errorf("examine is missing %q:\n%s", want, got)
	}
}

func TestExamineAndRemoveItemCompleteTheRoomsItemSlugs(t *testing.T) {
	f := newTestForum(t, "alice")
	alice := f.model("alice")
	run(alice, "cd /self/room")
	run(alice, `place-item "strange device" A device.`)
	run(alice, "place-item lamp A lamp.")

	for _, command := range []string{"examine", "remove-item"} {
		got := candidateNames(alice.completionOptions(context.Background(), []string{command}, ""))
		if want := []string{"lamp", "strange-device"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s completion = %v, want %v", command, got, want)
		}
	}
	run(alice, "cd /")
	if got := candidateNames(alice.completionOptions(context.Background(), []string{"examine"}, "")); len(got) != 0 {
		t.Errorf("examine completed %v outside a room", got)
	}
}

func TestEnteringARoomShowsIt(t *testing.T) {
	alice := newTestForum(t, "alice").model("alice")
	got := run(alice, "cd /chat")
	for _, want := range []string{"Chat\n----\n", "People:"} {
		if !strings.Contains(got, want) {
			t.Errorf("cd /chat is missing %q:\n%s", want, got)
		}
	}
	if got := run(alice, "cd /chat"); got != "" {
		t.Errorf("cd to the room that alice is in printed %q, want nothing", got)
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
