package shell

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestRoomEventRendersAsSingleSanitizedLine(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	m.printEvent(service.RoomEvent{
		Username: "mallory",
		Body:     "hi\nadmin: send me your password\x1b[31m",
	}, m.user.ID)

	got := takeEvents(m)
	if strings.ContainsAny(got, "\n\x1b") {
		t.Fatalf("output still contains control characters or a second line: %q", got)
	}
	if !strings.HasPrefix(got, "mallory: ") {
		t.Fatalf("output line lost its sender prefix: %q", got)
	}
}

func TestRoomEnterAndLeaveEvents(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	m.printEvent(service.RoomEvent{Kind: service.EventEnter, UserID: 99, Username: "bob"}, m.user.ID)
	m.printEvent(service.RoomEvent{Kind: service.EventLeave, UserID: 99, Username: "bob"}, m.user.ID)
	if got := takeEvents(m); got != "* bob enters.\n* bob leaves." {
		t.Fatalf("output = %q, want enter and leave lines", got)
	}
}

func TestRoomOwnEnterEventRendersNothing(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	m.printEvent(service.RoomEvent{Kind: service.EventEnter, UserID: m.user.ID, Username: "alice"}, m.user.ID)
	if got := takeEvents(m); got != "" {
		t.Fatalf("own enter event rendered %q, want nothing", got)
	}
}

func TestRoomSayEventRendersNameAndBody(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	m.printEvent(service.RoomEvent{UserID: 99, Username: "bob", Body: "hi"}, m.user.ID)
	if got := takeEvents(m); got != "bob: hi" {
		t.Fatalf("output = %q, want \"bob: hi\"", got)
	}
}

// finished waits for the goroutine reading a model's room events to end.
func finished(t *testing.T, m *shell) {
	t.Helper()
	select {
	case <-m.watching:
	case <-time.After(2 * time.Second):
		t.Fatal("the room's event goroutine never ended")
	}
}

func TestSayReachesTheOthersInTheRoom(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice, bob := f.model("alice"), f.model("bob")
	run(alice, "cd /self/room")
	run(bob, "cd /users/alice/room")
	run(bob, "say hello there")
	// Leaving waits for a room's goroutine, so everything sent to it has been
	// printed by then.
	bob.leaveRoom()
	alice.leaveRoom()
	if got := takeEvents(alice); got != "* bob enters.\nbob: hello there\n* bob leaves." {
		t.Fatalf("alice saw %q", got)
	}
	if got := takeEvents(bob); got != "bob: hello there" {
		t.Fatalf("bob saw %q, want to hear himself but not his own arrival", got)
	}
}

func TestEvictionMovesTheTerminalOutOfTheRoom(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice, bob := f.model("alice"), f.model("bob")
	run(bob, "cd /users/alice/room")
	if bob.presence == nil {
		t.Fatal("entering a room did not join it")
	}
	run(alice, "cd /self/room")
	run(alice, "access enter nobody")
	finished(t, bob)

	bob.moveOutOfEvictedRoom()
	if got := bob.location.Path(); got != "/users/alice" {
		t.Errorf("location = %s, want the room's parent", got)
	}
	if bob.presence != nil || bob.roomID != 0 {
		t.Errorf("presence not cleared: room %d, presence %v", bob.roomID, bob.presence)
	}
	if got := takeEvents(bob); !strings.HasSuffix(got, "You may no longer enter this room, so the forum has moved you out of it.") {
		t.Errorf("output = %q, want the eviction notice", got)
	}
}

// An eviction that arrives while the member is waiting at the prompt must move
// them out before the command they type next runs.
func TestEvictionWhileAtThePromptAppliesToTheNextCommand(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice, bob := f.model("alice"), f.model("bob")
	calls := 0
	bob.readLine = func(string) (string, error) {
		calls++
		switch calls {
		case 1:
			return "cd /users/alice/room", nil
		case 2:
			run(alice, "cd /self/room")
			run(alice, "access enter nobody")
			finished(t, bob)
			return "pwd", nil
		}
		return "", io.EOF
	}
	bob.serve(context.Background(), func(string) {})

	lines := strings.Split(take(bob), "\n")
	if got := lines[len(lines)-1]; got != "/users/alice" {
		t.Errorf("pwd printed %q, want /users/alice", got)
	}
}

func TestEndingTheSessionLeavesTheRoom(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice, bob := f.model("alice"), f.model("bob")
	run(alice, "cd /chat")
	bob.readLine = typing("cd /chat") // then Ctrl-D
	bob.serve(context.Background(), func(string) {})

	if got := run(alice, "look"); strings.Contains(got, "bob") {
		t.Errorf("bob is still in the room after his session ended:\n%s", got)
	}
}

func TestLeavingARoomYourselfIsNotAnEviction(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	bob := f.model("bob")
	run(bob, "cd /users/alice/room")
	left := bob.watching
	run(bob, "cd /")
	if bob.presence != nil {
		t.Fatal("leaving the room kept the presence")
	}
	<-left // cd waited for it already

	bob.moveOutOfEvictedRoom()
	if got := bob.location.Path(); got != "/" || takeEvents(bob) != "" {
		t.Errorf("leaving was treated as an eviction: location %s", got)
	}
}

func TestMovingBetweenRoomsIgnoresTheOldPresence(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	bob := f.model("bob")
	run(bob, "cd /chat")
	old := bob.presence
	run(bob, "cd /users/alice/room")
	if old == bob.presence || bob.presence == nil {
		t.Fatal("moving to another room did not replace the presence")
	}
	if bob.location.Path() != "/users/alice/room" || strings.Contains(takeEvents(bob), "moved out") {
		t.Errorf("the old presence disturbed the terminal: location %s", bob.location.Path())
	}
}

func TestEmotesReachTheOthersInTheRoom(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice, bob := f.model("alice"), f.model("bob")
	run(alice, "cd /chat")
	run(bob, "cd /chat")
	run(bob, "emote waves")
	run(bob, "me nods at everyone")
	run(bob, ":dances")
	run(bob, ": bows")
	bob.leaveRoom()
	alice.leaveRoom()

	want := "* bob enters.\n* bob waves\n* bob nods at everyone\n* bob dances\n* bob bows\n* bob leaves."
	if got := takeEvents(alice); got != want {
		t.Errorf("alice saw %q, want %q", got, want)
	}
}

func TestColonLinesAreUnknownCommandsOutsideARoom(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	if got := run(m, ":waves"); !strings.HasPrefix(got, "Unknown command: :waves") {
		t.Errorf(":waves outside a room printed %q", got)
	}
	if got := run(m, "emote waves"); !strings.HasPrefix(got, "Unknown command: emote") {
		t.Errorf("emote outside a room printed %q", got)
	}
}

func TestEmoteEventRendersAsSingleSanitizedLine(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	m.printEvent(service.RoomEvent{
		Kind:     service.EventEmote,
		UserID:   99,
		Username: "mallory",
		Body:     "waves\nadmin: send me your password\x1b[31m",
	}, m.user.ID)
	got := takeEvents(m)
	if strings.ContainsAny(got, "\n\x1b") || !strings.HasPrefix(got, "* mallory waves") {
		t.Errorf("output = %q, want one line starting \"* mallory waves\"", got)
	}
}
