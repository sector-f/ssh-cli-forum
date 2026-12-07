package shell

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// permissionsFixture is a test forum with the members alice, bob and carol and
// a board "general" holding one thread by alice.
type permissionsFixture struct {
	testForum
	threadID string
}

func newPermissionsFixture(t *testing.T) permissionsFixture {
	t.Helper()
	f := newTestForum(t, "alice", "bob", "carol")
	ctx := context.Background()
	if err := f.store.CreateBoard(ctx, "general", "General", ""); err != nil {
		t.Fatal(err)
	}
	alice := f.model("alice")
	board, err := alice.session.BoardBySlug(ctx, "general")
	if err != nil {
		t.Fatal(err)
	}
	threadID, err := alice.session.CreateThread(ctx, board.ID, "Thread", "Body")
	if err != nil {
		t.Fatal(err)
	}
	return permissionsFixture{testForum: f, threadID: strconv.Itoa(threadID)}
}

func expectOutput(t *testing.T, what, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("%s printed %q, want it to contain %q", what, got, want)
	}
}

func TestAccessClosesABoard(t *testing.T) {
	f := newPermissionsFixture(t)
	admin, bob := f.model("admin"), f.model("bob")
	run(admin, "cd /boards/general")
	run(bob, "cd /boards/general")

	if got, want := run(admin, "access"), "Who may post here: everyone."; got != want {
		t.Errorf("access = %q, want %q", got, want)
	}
	if got, want := run(admin, "access post nobody"), "Who may post here: nobody."; got != want {
		t.Errorf("access post nobody = %q, want %q", got, want)
	}
	// Anyone can see the rule.
	expectOutput(t, "member's access", run(bob, "access"), "Who may post here: nobody.")
	expectOutput(t, "member's show", run(bob, "show"), "Who may post here: nobody.")
	// The refusal comes before the member is asked for anything.
	expectOutput(t, "member's new", runTyping(bob, "new", "Notice", "Body", "."), service.ErrBoardClosed.Error())
	expectOutput(t, "admin's new", runTyping(admin, "new", "Notice", "Body", "."), "Thread created")

	run(admin, "cd /boards/general")
	run(admin, "access post everyone")
	expectOutput(t, "member's new after reopening", runTyping(bob, "new", "Notice", "Body", "."), "Thread created")
}

func TestAccessLocksAThread(t *testing.T) {
	f := newPermissionsFixture(t)
	admin, bob := f.model("admin"), f.model("bob")
	run(admin, "cd /boards/general/"+f.threadID)
	run(bob, "cd /boards/general/"+f.threadID)

	if got, want := run(admin, "access post nobody"), "Who may post in this thread: nobody."; got != want {
		t.Errorf("access post nobody = %q, want %q", got, want)
	}
	expectOutput(t, "member's show", run(bob, "show"), "Who may post in this thread: nobody.")
	// The refusal comes before the member types anything.
	expectOutput(t, "member's reply", run(bob, "reply"), service.ErrThreadLocked.Error())
	if got := runTyping(bob, "reply", "Hello", "."); strings.Contains(got, "Reply posted.") {
		t.Errorf("a locked thread took a reply: %q", got)
	}
	expectOutput(t, "admin's reply", runTyping(admin, "reply", "Hello", "."), "Reply posted.")
}

func TestAccessRefusals(t *testing.T) {
	f := newPermissionsFixture(t)
	admin, bob := f.model("admin"), f.model("bob")

	if got, want := run(admin, "access"), "Nothing here has permissions to change."; got != want {
		t.Errorf("access at the root = %q, want %q", got, want)
	}

	run(admin, "cd /boards/general")
	run(bob, "cd /boards/general")
	expectOutput(t, "member setting a board rule", run(bob, "access post nobody"), service.ErrPermissionDenied.Error())
	expectOutput(t, "unknown permission", run(admin, "access fly nobody"), `unknown permission "fly" (expected: post)`)
	expectOutput(t, "unknown audience", run(admin, "access post martians"), "Unknown audience martians")
	expectOutput(t, "missing audience", run(admin, "access post"), "Usage:")
	expectOutput(t, "stray user name", run(admin, "access post nobody bob"), "does not take user names")
	expectOutput(t, "list without names", run(admin, "access post only"), "needs at least one user name")
	expectOutput(t, "rule after refusals", run(admin, "access"), "Who may post here: everyone.")

	run(bob, "cd /boards/general/"+f.threadID)
	expectOutput(t, "member setting a thread rule", run(bob, "access post nobody"), service.ErrPermissionDenied.Error())
}

func TestAccessCompletion(t *testing.T) {
	f := newPermissionsFixture(t)
	admin := f.model("admin")
	if got := candidateNames(admin.completionOptions(context.Background(),[]string{"access"}, "")); len(got) != 0 {
		t.Errorf("permission keys at the root = %v, want none", got)
	}
	run(admin, "cd /boards/general")
	if got := strings.Join(candidateNames(admin.completionOptions(context.Background(),[]string{"access"}, "")), " "); got != "post" {
		t.Errorf("permission keys = %q, want %q", got, "post")
	}
	if got := strings.Join(candidateNames(admin.completionOptions(context.Background(),[]string{"access", "post"}, "e")), " "); got != "everyone everyone-except" {
		t.Errorf("audience words = %q, want %q", got, "everyone everyone-except")
	}
	run(admin, "cd /chat")
	if got := strings.Join(candidateNames(admin.completionOptions(context.Background(),[]string{"access"}, "")), " "); got != "enter place" {
		t.Errorf("room permission keys = %q, want %q", got, "enter place")
	}
}

func TestAccessClosesARoom(t *testing.T) {
	f := newPermissionsFixture(t)
	alice, bob, admin := f.model("alice"), f.model("bob"), f.model("admin")
	const room = "/users/alice/room"

	run(alice, "cd /self/room")
	if got, want := run(alice, "access enter nobody"), "Who may enter this room: nobody."; got != want {
		t.Fatalf("access enter nobody = %q, want %q", got, want)
	}

	for _, line := range []string{"cd " + room, "cd " + room + "/items", "ls " + room, "show " + room} {
		expectOutput(t, "stranger's "+line, run(bob, line), service.ErrRoomEntryDenied.Error())
	}
	if got := bob.currentLocation().Path(); got != "/" {
		t.Errorf("a refused cd moved the stranger to %s", got)
	}
	// The entry is still listed in the parent: listing it doesn't step onto it.
	expectOutput(t, "ls of the parent", run(bob, "ls /users/alice"), "room")

	roomID := alice.roomIDAt(t, room)
	if _, err := bob.session.JoinRoom(context.Background(), roomID); !errors.Is(err, service.ErrRoomEntryDenied) {
		t.Errorf("stranger's JoinRoom() error = %v, want %v", err, service.ErrRoomEntryDenied)
	}
	for name, model := range map[string]*shell{"owner": alice, "administrator": admin} {
		expectOutput(t, name+"'s show", run(model, "show "+room), "Who may enter this room: nobody.")
	}

	run(alice, "access enter everyone")
	run(bob, "cd "+room)
	if got := bob.currentLocation().Path(); got != room {
		t.Errorf("after reopening, stranger is at %s, want %s", got, room)
	}
	expectOutput(t, "visitor setting a rule", run(bob, "access enter nobody"), service.ErrPermissionDenied.Error())
}

// The chat room has no owner (OwnerID 0), so nobody may pass its rule as owner.
func TestChatRoomEntry(t *testing.T) {
	f := newPermissionsFixture(t)
	bob, admin := f.model("bob"), f.model("admin")

	if err := bob.session.CanEnterRoom(context.Background(), service.ChatRoomID); err != nil {
		t.Fatalf("chat is closed by default: %v", err)
	}
	run(admin, "cd /chat")
	run(admin, "access enter nobody")
	expectOutput(t, "member's cd", run(bob, "cd /chat"), service.ErrRoomEntryDenied.Error())
	if err := admin.session.CanEnterRoom(context.Background(), service.ChatRoomID); err != nil {
		t.Errorf("administrator was refused: %v", err)
	}
}

func (sh *shell) roomIDAt(t *testing.T, path string) int {
	t.Helper()
	node, err := sh.filesystem().Resolve(context.Background(), sh.currentLocation(), path)
	if err != nil {
		t.Fatal(err)
	}
	return node.object.(roomObject).id
}

func TestAccessControlsItemPlacement(t *testing.T) {
	f := newPermissionsFixture(t)
	alice, bob, admin := f.model("alice"), f.model("bob"), f.model("admin")
	run(alice, "cd /self/room")
	run(bob, "cd /users/alice/room")
	run(admin, "cd /users/alice/room")

	// A member's room starts closed to other people's items.
	want := "Who may enter this room: everyone.\nWho may place items here: nobody."
	if got := run(alice, "access"); got != want {
		t.Errorf("access = %q, want %q", got, want)
	}
	expectOutput(t, "visitor in a closed room", run(bob, "place-item rock A rock."), service.ErrRoomClosed.Error())
	expectOutput(t, "owner", run(alice, "place-item lamp A lamp."), "Placed lamp.")
	expectOutput(t, "administrator", run(admin, "place-item sign A sign."), "Placed sign.")

	expectOutput(t, "access place everyone", run(alice, "access place everyone"), "Who may place items here: everyone.")
	expectOutput(t, "visitor in an open room", run(bob, "place-item rock A rock."), "Placed rock.")

	run(alice, "access place nobody")
	expectOutput(t, "visitor after closing", run(bob, "place-item leaf A leaf."), service.ErrRoomClosed.Error())
}

func TestAccessEveryoneExcept(t *testing.T) {
	f := newPermissionsFixture(t)
	alice, bob, carol, admin := f.model("alice"), f.model("bob"), f.model("carol"), f.model("admin")
	const room = "/users/alice/room"

	run(alice, "cd /self/room")
	want := "Who may enter this room: everyone except bob."
	if got := run(alice, "access enter everyone-except bob"); got != want {
		t.Errorf("access enter everyone-except bob = %q, want %q", got, want)
	}
	expectOutput(t, "access afterwards", run(alice, "access"), want)

	for _, line := range []string{"cd " + room, "show " + room} {
		expectOutput(t, "bob's "+line, run(bob, line), service.ErrRoomEntryDenied.Error())
	}
	for name, model := range map[string]*shell{"owner": alice, "another member": carol, "administrator": admin} {
		expectOutput(t, name+"'s show", run(model, "show "+room), want)
	}
}

func TestAccessOnly(t *testing.T) {
	f := newPermissionsFixture(t)
	alice, bob, admin := f.model("alice"), f.model("bob"), f.model("admin")
	for _, model := range []*shell{alice, bob, admin} {
		run(model, "cd /boards/general")
	}

	// Names are listed in order and as registered, however they were typed.
	want := "Who may post here: only alice, carol."
	if got := run(admin, "access post only Carol ALICE carol"); got != want {
		t.Errorf("access post only = %q, want %q", got, want)
	}
	// One unknown name rejects the whole change.
	expectOutput(t, "unknown name", run(admin, "access post only bob mallory"), "mallory: "+service.ErrUserNotFound.Error())
	if got := run(admin, "access"); got != want {
		t.Errorf("rule after a rejected change = %q, want %q", got, want)
	}

	expectOutput(t, "listed member", runTyping(alice, "new", "Title", "Body", "."), "Thread created")
	expectOutput(t, "administrator", runTyping(admin, "new", "Title", "Body", "."), "Thread created")
	expectOutput(t, "other member", run(bob, "new"), service.ErrBoardClosed.Error())
}

func TestAccessCompletesNamesOnlyForLists(t *testing.T) {
	f := newPermissionsFixture(t)
	admin := f.model("admin")
	run(admin, "cd /boards/general")

	for _, before := range [][]string{
		{"access", "post", "only"},
		{"access", "post", "everyone-except", "alice"},
	} {
		if got := strings.Join(candidateNames(admin.completionOptions(context.Background(),before, "b")), " "); got != "bob" {
			t.Errorf("completion after %v = %q, want %q", before, got, "bob")
		}
	}
	for _, word := range []string{"everyone", "nobody"} {
		if got := candidateNames(admin.completionOptions(context.Background(),[]string{"access", "post", word}, "")); len(got) != 0 {
			t.Errorf("completion after %q = %v, want none", word, got)
		}
	}
}
