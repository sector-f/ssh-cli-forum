package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func worldCommands() []command {
	return []command{
		{
			Name: "create-room", Group: "World",
			Description: "Create a room in the shared world.",
			Arguments: []commandArgument{
				argument("name", "Room name."),
				optionalArgument("description", "Room description."),
			},
			Handler: commandCall(func(m *sessionModel, args []string) { m.createWorldRoom(args) }),
		},
	}
}

func roomCommands() []command {
	return []command{
		{
			Name: "look", Group: "World",
			Description: "Look around the current room.",
			Handler: commandCallNoArgs(func(m *sessionModel) { m.lookWorldRoom() }),
		},
		{
			Name: "say", Group: "World",
			Description: "Say something to everyone in the current room.",
			Arguments: []commandArgument{{Name: "message", Description: "Message to send.", Variadic: true}},
			Handler: commandCall(func(m *sessionModel, args []string) { m.sayInWorldRoom(args) }),
		},
		{
			Name: "go", Group: "World",
			Description: "Go through a door in the current room.",
			Arguments: []commandArgument{{Name: "door", Description: "Door to go through.", Completion: completionDoorSlugs}},
			Handler: func(m *sessionModel, args []string) (bool, tea.Cmd) {
				return false, m.goThroughDoor(args)
			},
		},
		{
			Name: "create-door", Group: "World",
			Description: "Create a bidirectional door to another room.",
			Arguments: []commandArgument{
				argument("name", "Name of the door in this room."),
				{Name: "destination-room", Description: "Room to connect to.", Completion: completionRoomSlugs},
				optionalArgument("return-door-name", "Name of the door from the other room."),
			},
			Handler: commandCall(func(m *sessionModel, args []string) { m.createWorldDoor(args) }),
		},
		{
			Name: "place-item", Group: "World",
			Description: "Place an item in the current room.",
			Arguments: []commandArgument{
				argument("name", "Item name."),
				{Name: "description", Description: "Item description.", Variadic: true},
			},
			Handler: commandCall(func(m *sessionModel, args []string) { m.placeWorldItem(args) }),
		},
		{
			Name: "describe", Group: "World",
			Description: "Change the current room's description.",
			Arguments: []commandArgument{{Name: "description", Description: "New room description.", Variadic: true}},
			Handler: commandCall(func(m *sessionModel, args []string) { m.describeWorldRoom(args) }),
		},
		{
			Name: "examine", Group: "World",
			Description: "Read an item's description.",
			Arguments: []commandArgument{{Name: "item", Description: "Item to examine.", Completion: completionItemSlugs}},
			Handler: commandCall(func(m *sessionModel, args []string) { m.examineWorldItem(args) }),
		},
		{
			Name: "remove-item", Group: "World",
			Description: "Remove an item you placed, or any item in a room you own.",
			Arguments: []commandArgument{{Name: "item", Description: "Item to remove.", Completion: completionItemSlugs}},
			Handler: commandCall(func(m *sessionModel, args []string) { m.removeWorldItem(args) }),
		},
	}
}

func (m *sessionModel) createWorldRoom(args []string) {
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return
	}
	if len(args) < 1 || len(args) > 2 {
		m.addOutput("Usage: create-room <name> [description]")
		return
	}
	description := ""
	if len(args) == 2 {
		description = args[1]
	}
	room, err := m.world.CreateRoom(m.ctx, args[0], description)
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput(fmt.Sprintf("Created room: /world/rooms/%s", room.Slug))
}

func (m *sessionModel) currentWorldRoom() (service.WorldRoom, bool) {
	for node := m.currentLocation(); node != nil; node = node.Parent() {
		if room, ok := node.object.(roomObject); ok {
			return room.room, true
		}
	}
	return service.WorldRoom{}, false
}

func (m *sessionModel) lookWorldRoom() {
	room, ok := m.currentWorldRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return
	}
	content, err := (roomObject{room: room}).Display(m.filesystem())
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput(content)
}

func (m *sessionModel) sayInWorldRoom(args []string) {
	room, ok := m.currentWorldRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return
	}
	if len(args) == 0 {
		m.addOutput("Usage: say <message>")
		return
	}
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return
	}
	if err := m.world.Say(m.ctx, room.ID, strings.Join(args, " ")); err != nil {
		m.fail(err)
	}
}

func (m *sessionModel) goThroughDoor(args []string) tea.Cmd {
	room, ok := m.currentWorldRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return nil
	}
	if len(args) != 1 {
		m.addOutput("Usage: go <door>")
		return nil
	}
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return nil
	}
	door, err := m.world.GetDoorBySlug(m.ctx, room.ID, args[0])
	if err != nil {
		m.fail(err)
		return nil
	}
	target, err := m.filesystem().Resolve(m.filesystem().Root(), "/world/rooms/"+door.TargetRoomSlug)
	if err != nil {
		m.fail(err)
		return nil
	}
	m.location = target
	m.addOutput("You go through " + door.Name + " and enter " + door.TargetRoomName + ".")
	return m.syncWorldPresence()
}

func (m *sessionModel) createWorldDoor(args []string) {
	room, ok := m.currentWorldRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return
	}
	if len(args) < 2 || len(args) > 3 {
		m.addOutput("Usage: create-door <name> <destination-room> [return-door-name]")
		return
	}
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return
	}
	returnName := ""
	if len(args) == 3 {
		returnName = args[2]
	}
	if err := m.world.CreateDoor(m.ctx, room.ID, args[0], args[1], returnName); err != nil {
		m.fail(err)
		return
	}
	m.addOutput(fmt.Sprintf("Created a bidirectional door: %s -> %s", args[0], args[1]))
}

func (m *sessionModel) placeWorldItem(args []string) {
	room, ok := m.currentWorldRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return
	}
	if len(args) < 2 {
		m.addOutput("Usage: place-item <name> <description...>")
		return
	}
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return
	}
	if err := m.world.CreateItem(m.ctx, room.ID, args[0], strings.Join(args[1:], " ")); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Placed " + args[0] + ".")
}

func (m *sessionModel) describeWorldRoom(args []string) {
	room, ok := m.currentWorldRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return
	}
	if len(args) == 0 {
		m.addOutput("Usage: describe <description...>")
		return
	}
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return
	}
	if err := m.world.SetRoomDescription(m.ctx, room.ID, strings.Join(args, " ")); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Room description updated.")
}

func (m *sessionModel) examineWorldItem(args []string) {
	room, ok := m.currentWorldRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return
	}
	if len(args) != 1 {
		m.addOutput("Usage: examine <item>")
		return
	}
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return
	}
	item, err := m.world.GetItemBySlug(m.ctx, room.ID, args[0])
	if err != nil {
		m.fail(err)
		return
	}
	m.addOutput(item.Name)
	m.addOutput(strings.Repeat("-", len([]rune(item.Name))))
	m.addOutput(item.Description)
	m.addOutput("Placed by " + item.Creator + ".")
}

func (m *sessionModel) removeWorldItem(args []string) {
	room, ok := m.currentWorldRoom()
	if !ok {
		m.addOutput("You are not in a room.")
		return
	}
	if len(args) != 1 {
		m.addOutput("Usage: remove-item <item>")
		return
	}
	if m.world == nil {
		m.addOutput("The world is unavailable.")
		return
	}
	if err := m.world.DeleteItem(m.ctx, room.ID, args[0]); err != nil {
		m.fail(err)
		return
	}
	m.addOutput("Item removed.")
}

func (m *sessionModel) syncWorldPresence() tea.Cmd {
	room, ok := m.currentWorldRoom()
	roomID := 0
	if ok {
		roomID = room.ID
	}
	if roomID == m.worldRoomID {
		return nil
	}
	if m.worldCancel != nil {
		m.worldCancel()
		m.worldCancel = nil
	}
	m.worldGeneration++
	m.worldEvents = nil
	m.worldRoomID = roomID
	if roomID == 0 || m.world == nil {
		return nil
	}
	subscription, err := m.world.JoinRoom(m.ctx, roomID)
	if err != nil {
		m.worldRoomID = 0
		m.fail(err)
		return nil
	}
	m.worldEvents = subscription.Events
	m.worldCancel = subscription.Cancel
	return waitForWorldMessage(m.worldGeneration, m.worldEvents)
}

func (m *sessionModel) roomSlugs() []string {
	if m.world == nil {
		return nil
	}
	rooms, err := m.world.ListRooms(m.ctx)
	if err != nil {
		return nil
	}
	values := make([]string, 0, len(rooms))
	for _, room := range rooms {
		values = append(values, room.Slug)
	}
	return values
}

func (m *sessionModel) doorSlugs() []string {
	room, ok := m.currentWorldRoom()
	if !ok || m.world == nil {
		return nil
	}
	doors, err := m.world.ListDoors(m.ctx, room.ID)
	if err != nil {
		return nil
	}
	values := make([]string, 0, len(doors))
	for _, door := range doors {
		values = append(values, door.Slug)
	}
	return values
}

func (m *sessionModel) itemSlugs() []string {
	room, ok := m.currentWorldRoom()
	if !ok || m.world == nil {
		return nil
	}
	items, err := m.world.ListItems(m.ctx, room.ID)
	if err != nil {
		return nil
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		values = append(values, item.Slug)
	}
	return values
}
