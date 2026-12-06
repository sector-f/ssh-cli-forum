package shell

import (
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func roomCommands() []command {
	return []command{
		{
			Name: "look", Group: "Room",
			Description: "Look around the current room.",
			Handler:     commandCallNoArgs(func(sh *shell) { sh.lookRoom() }),
		},
		{
			Name: "say", Group: "Room",
			Description: "Say something to everyone in the current room.",
			Arguments:   []commandArgument{variadicArgument("message", "Message to send.")},
			Handler:     commandCall(func(sh *shell, args []string) { sh.sayInRoom(args) }),
		},
		{
			Name: "place-item", Group: "Room",
			Description: "Place an item in the current room.",
			Arguments: []commandArgument{
				argument("name", "Item name."),
				variadicArgument("description", "Item description."),
			},
			Handler: commandCall(func(sh *shell, args []string) { sh.placeItem(args) }),
		},
		{
			Name: "describe", Group: "Room",
			Description: "Change the current room's description.",
			Arguments:   []commandArgument{variadicArgument("description", "New room description.")},
			Handler:     commandCall(func(sh *shell, args []string) { sh.describeRoom(args) }),
		},
		{
			Name: "examine", Group: "Room",
			Description: "Read an item's description.",
			Arguments:   []commandArgument{argument("item", "Item to examine.").completedBy(completeCurrentRoomDirectory("items"))},
			Handler:     commandCall(func(sh *shell, args []string) { sh.examineItem(args) }),
		},
		{
			Name: "remove-item", Group: "Room",
			Description: "Remove an item you placed, or any item in a room you own.",
			Arguments:   []commandArgument{argument("item", "Item to remove.").completedBy(completeCurrentRoomDirectory("items"))},
			Handler:     commandCall(func(sh *shell, args []string) { sh.removeItem(args) }),
		},
	}
}

// currentRoomNode walks up from the current location to the node of the room
// the member is in.
func (sh *shell) currentRoomNode() (*pathNode, bool) {
	for node := sh.currentLocation(); node != nil; node = node.Parent() {
		if _, ok := node.object.(roomObject); ok {
			return node, true
		}
	}
	return nil, false
}

func (sh *shell) currentRoom() (roomObject, bool) {
	node, ok := sh.currentRoomNode()
	if !ok {
		return roomObject{}, false
	}
	return node.object.(roomObject), true
}

// requireRoom returns the current room, or reports why none is usable and
// returns false.
func (sh *shell) requireRoom() (roomObject, bool) {
	room, ok := sh.currentRoom()
	if !ok {
		sh.addOutput("You are not in a room.")
		return roomObject{}, false
	}
	return room, true
}

func (sh *shell) lookRoom() {
	room, ok := sh.currentRoom()
	if !ok {
		sh.addOutput("You are not in a room.")
		return
	}
	content, err := room.Display(sh.filesystem())
	if err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput(content)
}

func (sh *shell) sayInRoom(args []string) {
	if sh.presence == nil {
		sh.addOutput("You are not in a room.")
		return
	}
	if err := sh.presence.Say(sh.ctx, strings.Join(args, " ")); err != nil {
		sh.fail(err)
	}
}

func (sh *shell) placeItem(args []string) {
	room, ok := sh.requireRoom()
	if !ok {
		return
	}
	if err := sh.session.CreateItem(sh.ctx, room.id, args[0], strings.Join(args[1:], " ")); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Placed " + args[0] + ".")
}

func (sh *shell) describeRoom(args []string) {
	room, ok := sh.requireRoom()
	if !ok {
		return
	}
	if err := sh.session.SetRoomDescription(sh.ctx, room.id, strings.Join(args, " ")); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Room description updated.")
}

func (sh *shell) examineItem(args []string) {
	room, ok := sh.requireRoom()
	if !ok {
		return
	}
	item, err := sh.session.Item(sh.ctx, room.id, args[0])
	if err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput(item.Name)
	sh.addOutput(strings.Repeat("-", len([]rune(item.Name))))
	sh.addOutput(item.Description)
	sh.addOutput("Placed by " + item.Creator + ".")
}

func (sh *shell) removeItem(args []string) {
	room, ok := sh.requireRoom()
	if !ok {
		return
	}
	if err := sh.session.DeleteItem(sh.ctx, room.id, args[0]); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Item removed.")
}

// syncPresence joins the room the member is standing in, and leaves the one they
// were in before.
func (sh *shell) syncPresence() {
	room, ok := sh.currentRoom()
	roomID := 0
	if ok {
		roomID = room.id
	}
	if roomID == sh.roomID {
		return
	}
	sh.leaveRoom()
	sh.roomID = roomID
	if roomID == 0 {
		return
	}
	presence, err := sh.session.JoinRoom(sh.ctx, roomID)
	if err != nil {
		sh.roomID = 0
		sh.fail(err)
		return
	}
	sh.presence = presence
	sh.watching = make(chan struct{})
	go sh.watch(presence, sh.user.ID, sh.watching)
}

// leaveRoom leaves the current room, if any, and waits until its events have
// been printed.
func (sh *shell) leaveRoom() {
	if sh.presence == nil {
		return
	}
	sh.presence.Leave()
	<-sh.watching
	sh.roomID = 0
	sh.presence = nil
}

// watch prints a presence's events until it ends. If the room dropped the member
// it says so and flags it; it never touches location, which belongs to the main
// loop.
func (sh *shell) watch(p *service.Presence, self int, done chan<- struct{}) {
	defer close(done)
	for event := range p.Events {
		sh.printEvent(event, self)
	}
	if p.Evicted() {
		writeLines(sh.events, "You can no longer enter this room; you have been moved out.")
		sh.evicted.Store(p)
	}
}

// printEvent shows a room event to the member whose ID is self.
func (sh *shell) printEvent(event service.RoomEvent, self int) {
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
			writeLines(sh.events, "* "+cleanTerminalText(event.Username)+" "+verb+".")
		}
	default: // EventSay
		writeLines(sh.events, cleanTerminalText(event.Username)+": "+cleanTerminalText(event.Body))
	}
}
