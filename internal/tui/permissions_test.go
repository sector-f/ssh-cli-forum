package tui

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/storage/sqlite"
)

// permissionsFixture is a real store with an administrator, the members alice,
// bob and carol, and a board "general" holding one topic by alice.
type permissionsFixture struct {
	t       *testing.T
	store   *sqlite.Store
	world   *service.WorldService
	topicID string
}

func newPermissionsFixture(t *testing.T) permissionsFixture {
	t.Helper()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "permissions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	must(store.Migrate())
	must(store.BootstrapAdmin(ctx, "admin", []byte("admin-key")))
	for _, name := range []string{"alice", "bob", "carol"} {
		must(store.CreateInvite(ctx, name+"-invite", time.Now().Add(time.Hour)))
		must(store.CreateUser(ctx, name, []byte(name+"-key"), name+"-invite", service.RoleMember))
	}
	must(store.CreateBoardWithDetails(ctx, "general", "General", "", 0, 0))

	f := permissionsFixture{t: t, store: store, world: service.NewWorldService(store, store, store)}
	alice := f.login("alice")
	board, err := alice.boards.GetBoardBySlug(ctx, "general")
	must(err)
	topicID, err := alice.boards.CreateThreadWithBody(ctx, "Topic", "Body", board.ID, alice.user.ID)
	must(err)
	f.topicID = strconv.Itoa(topicID)
	return f
}

// login returns a session model for one user, standing at the root.
func (f permissionsFixture) login(username string) *sessionModel {
	f.t.Helper()
	ctx := context.Background()
	user, err := f.store.GetUserByUsername(ctx, username)
	if err != nil {
		f.t.Fatal(err)
	}
	session := service.NewSession(user.ID, f.store, f.store, f.store)
	root := &pathNode{object: rootDirectory{currentUsername: username}}
	return &sessionModel{
		ctx: ctx, user: user, users: session, boards: session, world: f.world.NewSession(user.ID),
		location: root, filesystemRoot: root, input: textinput.New(),
	}
}

// run executes one command line and returns what it printed.
func run(m *sessionModel, line string) string {
	m.output = nil
	m.execute(line)
	return strings.Join(m.output, "\n")
}

// compose types lines into an open composition and returns what that printed.
func compose(m *sessionModel, lines ...string) string {
	m.output = nil
	for _, line := range lines {
		m.handleComposition(line)
	}
	return strings.Join(m.output, "\n")
}

func expectOutput(t *testing.T, what, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("%s printed %q, want it to contain %q", what, got, want)
	}
}

func TestAccessClosesABoard(t *testing.T) {
	f := newPermissionsFixture(t)
	admin, bob := f.login("admin"), f.login("bob")
	run(admin, "cd /boards/general")
	run(bob, "cd /boards/general")

	if got, want := run(admin, "access"), "Who may post here: anyone."; got != want {
		t.Errorf("access = %q, want %q", got, want)
	}
	if got, want := run(admin, "access post nobody"), "Who may post here: closed."; got != want {
		t.Errorf("access post nobody = %q, want %q", got, want)
	}
	// Anyone can see the rule.
	expectOutput(t, "member's access", run(bob, "access"), "Who may post here: closed.")
	expectOutput(t, "member's show", run(bob, "show"), "Who may post here: closed.")
	expectOutput(t, "member's new", run(bob, "new"), service.ErrBoardClosed.Error())
	if bob.compose != composeNone {
		t.Error("a refused 'new' still started composing")
	}
	expectOutput(t, "admin's new", run(admin, "new"), "Creating a topic")
	expectOutput(t, "admin's post", compose(admin, "Notice", "Body", "."), "Topic created")

	run(admin, "cd /boards/general")
	run(admin, "access post everyone")
	expectOutput(t, "member's new after reopening", run(bob, "new"), "Creating a topic")
}

func TestAccessLocksATopic(t *testing.T) {
	f := newPermissionsFixture(t)
	admin, bob := f.login("admin"), f.login("bob")
	run(admin, "cd /boards/general/"+f.topicID)
	run(bob, "cd /boards/general/"+f.topicID)

	if got, want := run(admin, "access post nobody"), "Who may post in this topic: closed."; got != want {
		t.Errorf("access post nobody = %q, want %q", got, want)
	}
	expectOutput(t, "member's show", run(bob, "show"), "Who may post in this topic: closed.")
	run(bob, "reply")
	expectOutput(t, "member's reply", compose(bob, "Hello", "."), service.ErrTopicLocked.Error())
	run(admin, "reply")
	expectOutput(t, "admin's reply", compose(admin, "Hello", "."), "Reply posted.")
}

func TestAccessRefusals(t *testing.T) {
	f := newPermissionsFixture(t)
	admin, bob := f.login("admin"), f.login("bob")

	if got, want := run(admin, "access"), "This location has no configurable permissions."; got != want {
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
	expectOutput(t, "rule after refusals", run(admin, "access"), "Who may post here: anyone.")

	run(bob, "cd /boards/general/"+f.topicID)
	expectOutput(t, "member setting a topic rule", run(bob, "access post nobody"), service.ErrPermissionDenied.Error())
}

func TestAccessCompletion(t *testing.T) {
	f := newPermissionsFixture(t)
	admin := f.login("admin")
	if got := displayCompletionCandidates(admin.completionOptions([]string{"access"}, "")); len(got) != 0 {
		t.Errorf("permission keys at the root = %v, want none", got)
	}
	run(admin, "cd /boards/general")
	if got := strings.Join(displayCompletionCandidates(admin.completionOptions([]string{"access"}, "")), " "); got != "post" {
		t.Errorf("permission keys = %q, want %q", got, "post")
	}
	if got := strings.Join(displayCompletionCandidates(admin.completionOptions([]string{"access", "post"}, "e")), " "); got != "everyone everyone-except" {
		t.Errorf("audience words = %q, want %q", got, "everyone everyone-except")
	}
	run(admin, "cd /chat")
	if got := strings.Join(displayCompletionCandidates(admin.completionOptions([]string{"access"}, "")), " "); got != "enter place" {
		t.Errorf("room permission keys = %q, want %q", got, "enter place")
	}
}

func TestAccessClosesARoom(t *testing.T) {
	f := newPermissionsFixture(t)
	alice, bob, admin := f.login("alice"), f.login("bob"), f.login("admin")
	const room = "/users/alice/room"

	run(alice, "cd /self/room")
	if got, want := run(alice, "access enter nobody"), "Who may enter this room: closed."; got != want {
		t.Fatalf("access enter nobody = %q, want %q", got, want)
	}

	for _, line := range []string{"cd " + room, "cd " + room + "/items", "ls " + room, "show " + room} {
		expectOutput(t, "stranger's "+line, run(bob, line), service.ErrRoomEntryDenied.Error())
	}
	if got := bob.currentLocation().Path(); got != "/" {
		t.Errorf("a refused cd moved the stranger to %s", got)
	}
	// The entry is still listed in the parent: listing it doesn't step onto it.
	expectOutput(t, "ls of the parent", run(bob, "ls /users/alice"), "room/")

	roomID := alice.worldRoomIDAt(t, room)
	if _, err := bob.world.JoinRoom(bob.ctx, roomID); !errors.Is(err, service.ErrRoomEntryDenied) {
		t.Errorf("stranger's JoinRoom() error = %v, want %v", err, service.ErrRoomEntryDenied)
	}
	for name, model := range map[string]*sessionModel{"owner": alice, "administrator": admin} {
		expectOutput(t, name+"'s show", run(model, "show "+room), "Who may enter this room: closed.")
	}

	run(alice, "access enter everyone")
	run(bob, "cd "+room)
	if got := bob.currentLocation().Path(); got != room {
		t.Errorf("after reopening, stranger is at %s, want %s", got, room)
	}
	expectOutput(t, "visitor setting a rule", run(bob, "access enter nobody"), service.ErrPermissionDenied.Error())
}

// The commons has no owner (OwnerID 0), so nobody may pass its rule as owner.
func TestCommonsEntry(t *testing.T) {
	f := newPermissionsFixture(t)
	bob, admin := f.login("bob"), f.login("admin")

	if err := bob.world.CanEnterRoom(bob.ctx, service.WorldCommonsID); err != nil {
		t.Fatalf("commons is closed by default: %v", err)
	}
	run(admin, "cd /chat")
	run(admin, "access enter nobody")
	expectOutput(t, "member's cd", run(bob, "cd /chat"), service.ErrRoomEntryDenied.Error())
	if err := admin.world.CanEnterRoom(admin.ctx, service.WorldCommonsID); err != nil {
		t.Errorf("administrator was refused: %v", err)
	}
}

func (m *sessionModel) worldRoomIDAt(t *testing.T, path string) int {
	t.Helper()
	node, err := m.filesystem().Resolve(m.currentLocation(), path)
	if err != nil {
		t.Fatal(err)
	}
	return node.object.(roomObject).id
}

func TestAccessControlsItemPlacement(t *testing.T) {
	f := newPermissionsFixture(t)
	alice, bob, admin := f.login("alice"), f.login("bob"), f.login("admin")
	run(alice, "cd /self/room")
	run(bob, "cd /users/alice/room")
	run(admin, "cd /users/alice/room")

	// A member's room starts closed to other people's items.
	want := "Who may enter this room: anyone.\nWho may place items here: closed."
	if got := run(alice, "access"); got != want {
		t.Errorf("access = %q, want %q", got, want)
	}
	expectOutput(t, "visitor in a closed room", run(bob, "place-item rock A rock."), service.ErrRoomClosed.Error())
	expectOutput(t, "owner", run(alice, "place-item lamp A lamp."), "Placed lamp.")
	expectOutput(t, "administrator", run(admin, "place-item sign A sign."), "Placed sign.")

	expectOutput(t, "access place everyone", run(alice, "access place everyone"), "Who may place items here: anyone.")
	expectOutput(t, "visitor in an open room", run(bob, "place-item rock A rock."), "Placed rock.")

	run(alice, "access place nobody")
	expectOutput(t, "visitor after closing", run(bob, "place-item leaf A leaf."), service.ErrRoomClosed.Error())
}

func TestAccessEveryoneExcept(t *testing.T) {
	f := newPermissionsFixture(t)
	alice, bob, carol, admin := f.login("alice"), f.login("bob"), f.login("carol"), f.login("admin")
	const room = "/users/alice/room"

	run(alice, "cd /self/room")
	want := "Who may enter this room: anyone except bob."
	if got := run(alice, "access enter everyone-except bob"); got != want {
		t.Errorf("access enter everyone-except bob = %q, want %q", got, want)
	}
	expectOutput(t, "access afterwards", run(alice, "access"), want)

	for _, line := range []string{"cd " + room, "show " + room} {
		expectOutput(t, "bob's "+line, run(bob, line), service.ErrRoomEntryDenied.Error())
	}
	for name, model := range map[string]*sessionModel{"owner": alice, "another member": carol, "administrator": admin} {
		expectOutput(t, name+"'s show", run(model, "show "+room), want)
	}
}

func TestAccessOnly(t *testing.T) {
	f := newPermissionsFixture(t)
	alice, bob, admin := f.login("alice"), f.login("bob"), f.login("admin")
	for _, model := range []*sessionModel{alice, bob, admin} {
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

	expectOutput(t, "listed member", run(alice, "new"), "Creating a topic")
	expectOutput(t, "administrator", run(admin, "new"), "Creating a topic")
	expectOutput(t, "other member", run(bob, "new"), service.ErrBoardClosed.Error())
}

func TestAccessCompletesNamesOnlyForLists(t *testing.T) {
	f := newPermissionsFixture(t)
	admin := f.login("admin")
	run(admin, "cd /boards/general")

	for _, before := range [][]string{
		{"access", "post", "only"},
		{"access", "post", "everyone-except", "alice"},
	} {
		if got := strings.Join(displayCompletionCandidates(admin.completionOptions(before, "b")), " "); got != "bob" {
			t.Errorf("completion after %v = %q, want %q", before, got, "bob")
		}
	}
	for _, word := range []string{"everyone", "nobody"} {
		if got := displayCompletionCandidates(admin.completionOptions([]string{"access", "post", word}, "")); len(got) != 0 {
			t.Errorf("completion after %q = %v, want none", word, got)
		}
	}
}
