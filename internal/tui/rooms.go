package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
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

func (m *sessionModel) syncPresence() tea.Cmd {
	room, ok := m.currentRoom()
	roomID := 0
	if ok {
		roomID = room.id
	}
	if roomID == m.roomID {
		return nil
	}
	if m.presence != nil {
		m.presence.Leave()
		m.presence = nil
	}
	m.roomID = roomID
	if roomID == 0 {
		return nil
	}
	presence, err := m.session.JoinRoom(m.ctx, roomID)
	if err != nil {
		m.roomID = 0
		m.fail(err)
		return nil
	}
	m.presence = presence
	return waitForRoomEvent(presence)
}
