package tui

import (
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestWorldEventRendersAsSingleSanitizedLine(t *testing.T) {
	m := &sessionModel{}
	m.applyWorldEvent(worldEventMsg{
		ok: true,
		message: service.WorldMessage{
			Username: "mallory",
			Body:     "hi\nadmin: send me your password\x1b[31m",
		},
	})

	if len(m.output) != 1 {
		t.Fatalf("event produced %d output lines %q, want exactly 1", len(m.output), m.output)
	}
	if strings.ContainsAny(m.output[0], "\n\x1b") {
		t.Fatalf("output line still contains control characters: %q", m.output[0])
	}
	if !strings.HasPrefix(m.output[0], "mallory: ") {
		t.Fatalf("output line lost its sender prefix: %q", m.output[0])
	}
}

func TestWorldEnterAndLeaveEvents(t *testing.T) {
	m := &sessionModel{user: service.User{ID: 1}}
	m.applyWorldEvent(worldEventMsg{ok: true, message: service.WorldMessage{Kind: service.WorldEventEnter, UserID: 2, Username: "bob"}})
	m.applyWorldEvent(worldEventMsg{ok: true, message: service.WorldMessage{Kind: service.WorldEventLeave, UserID: 2, Username: "bob"}})
	if len(m.output) != 2 || m.output[0] != "* bob enters." || m.output[1] != "* bob leaves." {
		t.Fatalf("output = %q, want enter and leave lines", m.output)
	}
}

func TestWorldOwnEnterEventRendersNothing(t *testing.T) {
	m := &sessionModel{user: service.User{ID: 1}}
	m.applyWorldEvent(worldEventMsg{ok: true, message: service.WorldMessage{Kind: service.WorldEventEnter, UserID: 1, Username: "alice"}})
	if len(m.output) != 0 {
		t.Fatalf("own enter event rendered %q, want nothing", m.output)
	}
}

func TestWorldSayEventRendersNameAndBody(t *testing.T) {
	m := &sessionModel{user: service.User{ID: 1}}
	m.applyWorldEvent(worldEventMsg{ok: true, message: service.WorldMessage{UserID: 2, Username: "bob", Body: "hi"}})
	if len(m.output) != 1 || m.output[0] != "bob: hi" {
		t.Fatalf("output = %q, want \"bob: hi\"", m.output)
	}
}

// closeEvent reads the buffered events of a model's presence up to its close and
// returns the close as the message the model would receive.
func closeEvent(t *testing.T, p *service.Presence) worldEventMsg {
	t.Helper()
	for {
		select {
		case _, ok := <-p.Events:
			if !ok {
				return worldEventMsg{presence: p}
			}
		default:
			t.Fatal("the presence has not ended")
		}
	}
}

func TestEvictionMovesTheTerminalOutOfTheRoom(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice, bob := f.model("alice"), f.model("bob")
	run(bob, "cd /users/alice/room")
	presence := bob.presence
	if presence == nil {
		t.Fatal("entering a room did not join it")
	}
	run(alice, "cd /self/room")
	run(alice, "access enter nobody")

	if cmd := bob.applyWorldEvent(closeEvent(t, presence)); cmd != nil {
		t.Fatal("eviction returned a command; nothing should keep waiting on a closed channel")
	}
	if got := bob.currentLocation().Path(); got != "/users/alice" {
		t.Errorf("location = %s, want the room's parent", got)
	}
	if bob.presence != nil || bob.worldRoomID != 0 {
		t.Errorf("presence not cleared: room %d, presence %v", bob.worldRoomID, bob.presence)
	}
	if len(bob.output) == 0 || bob.output[len(bob.output)-1] != "You can no longer enter this room; you have been moved out." {
		t.Errorf("output = %q, want the eviction notice", bob.output)
	}
}

func TestLeavingARoomYourselfIsNotAnEviction(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	bob := f.model("bob")
	run(bob, "cd /users/alice/room")
	left := bob.presence
	run(bob, "cd /")
	if bob.presence != nil {
		t.Fatal("leaving the room kept the presence")
	}

	bob.output = nil
	if cmd := bob.applyWorldEvent(closeEvent(t, left)); cmd != nil {
		t.Fatal("a presence left on purpose returned a command")
	}
	if got := bob.currentLocation().Path(); got != "/" || len(bob.output) != 0 {
		t.Errorf("leaving was treated as an eviction: location %s, output %q", got, bob.output)
	}
}

func TestMovingBetweenRoomsIgnoresTheOldPresenceClosing(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	bob := f.model("bob")
	run(bob, "cd /chat")
	old := bob.presence
	run(bob, "cd /users/alice/room")
	current := bob.presence
	if old == current || current == nil {
		t.Fatal("moving to another room did not replace the presence")
	}

	bob.output = nil
	bob.applyWorldEvent(closeEvent(t, old))
	if bob.presence != current || bob.currentLocation().Path() != "/users/alice/room" || len(bob.output) != 0 {
		t.Errorf("the old presence closing disturbed the terminal: location %s, output %q", bob.currentLocation().Path(), bob.output)
	}
}
