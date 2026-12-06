package tui

import (
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func roomCommands() []command {
	return []command{
		{
			Name: "look", Group: "Room",
			Description: "Look around the current room.",
			Handler:     commandCallNoArgs(func(m *sessionModel) { m.lookRoom() }),
		},
		{
			Name: "say", Group: "Room",
			Description: "Say something to everyone in the current room.",
			Arguments:   []commandArgument{variadicArgument("message", "Message to send.")},
			Handler:     commandCall(func(m *sessionModel, args []string) { m.sayInRoom(args) }),
		},
		{
			Name: "place-item", Group: "Room",
			Description: "Place an item in the current room.",
			Arguments: []commandArgument{
				argument("name", "Item name."),
				variadicArgument("description", "Item description."),
			},
			Handler: commandCall(func(m *sessionModel, args []string) { m.placeItem(args) }),
		},
		{
			Name: "describe", Group: "Room",
			Description: "Change the current room's description.",
			Arguments:   []commandArgument{variadicArgument("description", "New room description.")},
			Handler:     commandCall(func(m *sessionModel, args []string) { m.describeRoom(args) }),
		},
		{
			Name: "examine", Group: "Room",
			Description: "Read an item's description.",
			Arguments:   []commandArgument{argument("item", "Item to examine.").completedBy(completeCurrentRoomDirectory("items"))},
			Handler:     commandCall(func(m *sessionModel, args []string) { m.examineItem(args) }),
		},
		{
			Name: "remove-item", Group: "Room",
			Description: "Remove an item you placed, or any item in a room you own.",
			Arguments:   []commandArgument{argument("item", "Item to remove.").completedBy(completeCurrentRoomDirectory("items"))},
			Handler:     commandCall(func(m *sessionModel, args []string) { m.removeItem(args) }),
		},
	}
}

// currentRoomNode walks up from the current location to the node of the room
// the member is in.
func (m *sessionModel) currentRoomNode() (*pathNode, bool) {
	for node := m.currentLocation(); node != nil; node = node.Parent() {
		if _, ok := node.object.(roomObject); ok {
			return node, true
		}
	}
	return nil, false
}

func (m *sessionModel) currentRoom() (roomObject, bool) {
	node, ok := m.currentRoomNode()
	if !ok {
		return roomObject{}, false
	}
	return node.object.(roomObject), true
}

// requireRoom returns the current room, or reports why none is usable and
// returns false.
func (m *sessionModel) requireRoom() (roomObject, bool) {
	room, ok := m.currentRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return roomObject{}, false
	}
	return room, true
}

func (m *sessionModel) lookRoom() {
	room, ok := m.currentRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return
	}
	content, err := room.Display(m.filesystem())
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput(content)
}

func (m *sessionModel) sayInRoom(args []string) {
	if m.presence == nil {
		m.addOutput("You are not in a room.")
		return
	}
	if err := m.presence.Say(m.ctx, strings.Join(args, " ")); err != nil {
		m.fail(err)
	}
}

func (m *sessionModel) placeItem(args []string) {
	room, ok := m.requireRoom()
	if !ok {
		return
	}
	if err := m.session.CreateItem(m.ctx, room.id, args[0], strings.Join(args[1:], " ")); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Placed " + args[0] + ".")
}

func (m *sessionModel) describeRoom(args []string) {
	room, ok := m.requireRoom()
	if !ok {
		return
	}
	if err := m.session.SetRoomDescription(m.ctx, room.id, strings.Join(args, " ")); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Room description updated.")
}

func (m *sessionModel) examineItem(args []string) {
	room, ok := m.requireRoom()
	if !ok {
		return
	}
	item, err := m.session.Item(m.ctx, room.id, args[0])
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput(item.Name)
	m.addOutput(strings.Repeat("-", len([]rune(item.Name))))
	m.addOutput(item.Description)
	m.addOutput("Placed by " + item.Creator + ".")
}

func (m *sessionModel) removeItem(args []string) {
	room, ok := m.requireRoom()
	if !ok {
		return
	}
	if err := m.session.DeleteItem(m.ctx, room.id, args[0]); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Item removed.")
}

// syncPresence joins the room the member is standing in, and leaves the one they
// were in before.
func (m *sessionModel) syncPresence() {
	room, ok := m.currentRoom()
	roomID := 0
	if ok {
		roomID = room.id
	}
	if roomID == m.roomID {
		return
	}
	m.leaveRoom()
	m.roomID = roomID
	if roomID == 0 {
		return
	}
	presence, err := m.session.JoinRoom(m.ctx, roomID)
	if err != nil {
		m.roomID = 0
		m.fail(err)
		return
	}
	m.presence = presence
	m.watching = make(chan struct{})
	go m.watch(presence, m.user.ID, m.watching)
}

// leaveRoom leaves the current room, if any, and waits until its events have
// been printed.
func (m *sessionModel) leaveRoom() {
	if m.presence == nil {
		return
	}
	m.presence.Leave()
	<-m.watching
	m.roomID = 0
	m.presence = nil
}

// watch prints a presence's events until it ends. If the room dropped the member
// it says so and flags it; it never touches location, which belongs to the main
// loop.
func (m *sessionModel) watch(p *service.Presence, self int, done chan<- struct{}) {
	defer close(done)
	for event := range p.Events {
		m.printEvent(event, self)
	}
	if p.Evicted() {
		writeLines(m.events, "You can no longer enter this room; you have been moved out.")
		m.evicted.Store(p)
	}
}

// printEvent shows a room event to the member whose ID is self.
func (m *sessionModel) printEvent(event service.RoomEvent, self int) {
	// Strip control characters from the event text BEFORE it is written.
	// writeLines splits on newlines, so a newline left in a message would become
	// a second output line with no "name:" prefix and let one member forge
	// another's line. This is not redundant with writeLines's own cleaning; do
	// not remove it.
	switch event.Kind {
	case service.EventEnter, service.EventLeave:
		// Your own arrival and departure are implied by what you just did.
		if event.UserID != self {
			verb := "enters"
			if event.Kind == service.EventLeave {
				verb = "leaves"
			}
			writeLines(m.events, "* "+cleanTerminalText(event.Username)+" "+verb+".")
		}
	default: // EventSay
		writeLines(m.events, cleanTerminalText(event.Username)+": "+cleanTerminalText(event.Body))
	}
}
