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

func newEvictionTestModel() (*sessionModel, *pathNode) {
	root := rootNode()
	room := &pathNode{name: "chat", object: roomObject{id: service.WorldCommonsID}, parent: root}
	items := &pathNode{name: "items", object: itemsDirectory{roomID: service.WorldCommonsID}, parent: room}
	m := &sessionModel{
		user:     service.User{ID: 1, Username: "alice"},
		location: items, filesystemRoot: root,
		worldRoomID: service.WorldCommonsID, worldGeneration: 3,
		worldEvents: make(chan service.WorldMessage), worldCancel: func() {},
	}
	return m, root
}

func TestEvictionMovesTheTerminalOutOfTheRoom(t *testing.T) {
	m, root := newEvictionTestModel()
	if cmd := m.applyWorldEvent(worldEventMsg{generation: 3, ok: false}); cmd != nil {
		t.Fatal("eviction returned a command; nothing should keep waiting on a closed channel")
	}
	if m.location != root {
		t.Errorf("location = %s, want the room's parent", m.location.Path())
	}
	if m.worldRoomID != 0 || m.worldEvents != nil || m.worldCancel != nil {
		t.Errorf("presence not cleared: room %d, events %v, cancel set %v", m.worldRoomID, m.worldEvents, m.worldCancel != nil)
	}
	if len(m.output) != 1 || m.output[0] != "You can no longer enter this room; you have been moved out." {
		t.Errorf("output = %q, want the eviction notice", m.output)
	}
}

func TestStaleClosedSubscriptionIsIgnored(t *testing.T) {
	m, _ := newEvictionTestModel()
	before := m.location
	if cmd := m.applyWorldEvent(worldEventMsg{generation: 2, ok: false}); cmd != nil {
		t.Fatal("stale event returned a command")
	}
	if m.location != before || m.worldRoomID != service.WorldCommonsID || m.worldEvents == nil || m.worldCancel == nil {
		t.Error("a stale closed subscription changed the terminal's state")
	}
	if len(m.output) != 0 {
		t.Errorf("stale event printed %q", m.output)
	}
}

func TestClosedSubscriptionOutsideARoomPrintsNothing(t *testing.T) {
	m := &sessionModel{worldGeneration: 3}
	m.applyWorldEvent(worldEventMsg{generation: 3, ok: false})
	if len(m.output) != 0 {
		t.Errorf("output = %q, want nothing", m.output)
	}
}
