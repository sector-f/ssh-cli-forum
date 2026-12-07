package shell

import "testing"

func TestWhoListsConnectedMembersAndTheirRooms(t *testing.T) {
	f := newTestForum(t, "alice", "bob", "carol", "dave")
	alice, bob, dave := f.model("alice"), f.model("bob"), f.model("dave")
	f.model("carol") // connected, standing at the root, like dave
	run(alice, "cd /chat")
	run(bob, "cd /self/room")
	run(bob, "access enter only alice")

	want := "alice  /chat\nbob    in a private room\ncarol\ndave"
	if got := run(dave, "who"); got != want {
		t.Errorf("who as dave =\n%s\nwant\n%s", got, want)
	}
	want = "alice  /chat\nbob    /users/bob/room\ncarol\ndave"
	if got := run(alice, "who"); got != want {
		t.Errorf("who as alice =\n%s\nwant\n%s", got, want)
	}
}

func TestProfileSaysOnlineNowWhileConnected(t *testing.T) {
	f := newTestForum(t, "alice", "bob", "carol")
	f.model("alice") // connected
	bob := f.model("bob")

	if got := lineWithPrefix(run(bob, "show /users/alice"), "Last seen: "); got != "Last seen: online now" {
		t.Errorf("alice's profile says %q while she is connected", got)
	}
	if got := lineWithPrefix(run(bob, "show /users/carol"), "Last seen: "); got != "Last seen: never" {
		t.Errorf("carol's profile says %q, want never", got)
	}
}
