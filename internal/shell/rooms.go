package shell

import (
	"context"
	"fmt"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// roomObject is a member's personal room or the chat room. Both are the same
// kind of object and differ only in their data. A room is a leaf in the tree.
// Its items appear in the output of look and show, and members refer to items
// by name in examine and remove-item.
type roomObject struct {
	id int
}

func (roomObject) Commands() []command { return roomCommands() }

func (r roomObject) CanEnter(ctx context.Context, fs virtualFilesystem) error {
	return fs.session.CanEnterRoom(ctx, r.id)
}

func (r roomObject) Permissions(ctx context.Context, fs virtualFilesystem) ([]service.PermissionSetting, error) {
	return fs.session.RoomPermissions(ctx, r.id)
}

func (r roomObject) SetPermission(ctx context.Context, fs virtualFilesystem, key string, base service.Audience, except []string) error {
	return fs.session.SetRoomPermission(ctx, r.id, key, base, except)
}

func (r roomObject) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	return r.render(ctx, fs, true)
}

// render returns the room's title, description, items and people. It also
// includes the permission rules if withPermissions is true.
func (r roomObject) render(ctx context.Context, fs virtualFilesystem, withPermissions bool) (string, error) {
	room, err := fs.session.Room(ctx, r.id)
	if err != nil {
		return "", err
	}
	items, err := fs.session.ListItems(ctx, r.id)
	if err != nil {
		return "", err
	}
	occupants, err := fs.session.Occupants(ctx, r.id)
	if err != nil {
		return "", err
	}

	var content strings.Builder
	title := room.Title()
	fmt.Fprintf(&content, "%s\n%s\n", title, strings.Repeat("-", len([]rune(title))))
	if room.Description != "" {
		fmt.Fprintf(&content, "%s\n", room.Description)
	}
	if withPermissions {
		settings, err := r.Permissions(ctx, fs)
		if err != nil {
			return "", err
		}
		writePermissions(&content, settings)
	}
	content.WriteString("\nItems:\n")
	if len(items) == 0 {
		content.WriteString("  (none)\n")
	} else {
		for _, item := range items {
			// The slug is what examine and remove-item take.
			if item.Slug != item.Name {
				fmt.Fprintf(&content, "  %s (%s)\n", item.Name, item.Slug)
			} else {
				fmt.Fprintf(&content, "  %s\n", item.Name)
			}
		}
	}
	content.WriteString("People:\n")
	if len(occupants) == 0 {
		content.WriteString("  (none)\n")
	} else {
		for _, occupant := range occupants {
			fmt.Fprintf(&content, "  %s\n", occupant.Username)
		}
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

func roomCommands() []command {
	return []command{
		{
			Name:        "look",
			Group:       "Room",
			Description: "Look around the current room.",
			Handler:     func(sh *shell, ctx context.Context, _ []string) { sh.lookRoom(ctx) },
		},
		{
			Name:        "say",
			Group:       "Room",
			Description: "Say something to everyone in the current room.",
			Arguments:   []commandArgument{variadicArgument("message", "Message to send.")},
			Handler:     (*shell).sayInRoom,
		},
		{
			Name:        "emote",
			Aliases:     []string{"me"},
			Group:       "Room",
			Description: "Do something everyone in the room sees.",
			Arguments:   []commandArgument{variadicArgument("action", "What you do, such as \"waves\".")},
			Handler:     (*shell).emoteInRoom,
		},
		{
			Name:        "place-item",
			Group:       "Room",
			Description: "Place an item in the current room.",
			Arguments: []commandArgument{
				argument("name", "Item name."),
				variadicArgument("description", "Item description."),
			},
			Handler: (*shell).placeItem,
		},
		{
			Name:        "describe",
			Group:       "Room",
			Description: "Change the current room's description.",
			Arguments:   []commandArgument{variadicArgument("description", "New room description.")},
			Handler:     (*shell).describeRoom,
		},
		{
			Name:        "examine",
			Group:       "Room",
			Description: "Read an item's description.",
			Arguments:   []commandArgument{argument("item", "Item to examine.").completedBy(completeRoomItems)},
			Handler:     (*shell).examineItem,
		},
		{
			Name:        "remove-item",
			Group:       "Room",
			Description: "Remove an item you placed, or any item in a room you own.",
			Arguments:   []commandArgument{argument("item", "Item to remove.").completedBy(completeRoomItems)},
			Handler:     (*shell).removeItem,
		},
	}
}

// currentRoom returns the room the member is standing in.
func (sh *shell) currentRoom() (roomObject, bool) {
	room, ok := sh.location.object.(roomObject)
	return room, ok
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

func (sh *shell) lookRoom(ctx context.Context) {
	room, ok := sh.requireRoom()
	if !ok {
		return
	}
	content, err := room.render(ctx, sh.fs, false)
	if err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput(content)
}

func (sh *shell) sayInRoom(ctx context.Context, args []string) {
	if sh.presence == nil {
		sh.addOutput("You are not in a room.")
		return
	}
	if err := sh.presence.Say(ctx, strings.Join(args, " ")); err != nil {
		sh.fail(err)
	}
}

func (sh *shell) emoteInRoom(ctx context.Context, args []string) {
	if sh.presence == nil {
		sh.addOutput("You are not in a room.")
		return
	}
	if err := sh.presence.Emote(ctx, strings.Join(args, " ")); err != nil {
		sh.fail(err)
	}
}

func (sh *shell) placeItem(ctx context.Context, args []string) {
	room, ok := sh.requireRoom()
	if !ok {
		return
	}
	if err := sh.session.CreateItem(ctx, room.id, args[0], strings.Join(args[1:], " ")); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Placed " + args[0] + ".")
}

func (sh *shell) describeRoom(ctx context.Context, args []string) {
	room, ok := sh.requireRoom()
	if !ok {
		return
	}
	if err := sh.session.SetRoomDescription(ctx, room.id, strings.Join(args, " ")); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Room description updated.")
}

func (sh *shell) examineItem(ctx context.Context, args []string) {
	room, ok := sh.requireRoom()
	if !ok {
		return
	}
	item, err := sh.session.Item(ctx, room.id, args[0])
	if err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput(item.Name)
	sh.addOutput(strings.Repeat("-", len([]rune(item.Name))))
	sh.addOutput(item.Description)
	sh.addOutput("Placed by " + item.Creator + ".")
}

func (sh *shell) removeItem(ctx context.Context, args []string) {
	room, ok := sh.requireRoom()
	if !ok {
		return
	}
	if err := sh.session.DeleteItem(ctx, room.id, args[0]); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Item removed.")
}

// syncPresence joins the room the member is standing in, and leaves the one they
// were in before.
func (sh *shell) syncPresence(ctx context.Context) {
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
	presence, err := sh.session.JoinRoom(ctx, roomID)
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

// watch prints a presence's events until the presence ends. If the room
// dropped the member, watch tells the member and records the eviction in
// sh.evicted. It never changes location, because only the main loop changes
// location.
func (sh *shell) watch(p *service.Presence, self int, done chan<- struct{}) {
	defer close(done)
	for event := range p.Events {
		sh.printEvent(event, self)
	}
	if p.Evicted() {
		writeLines(sh.events, "You may no longer enter this room, so the forum has moved you out of it.")
		sh.evicted.Store(p)
	}
}

// printNotices prints each notice the member is sent, until the channel closes.
func (sh *shell) printNotices(notices <-chan string) {
	for notice := range notices {
		writeLines(sh.events, "* "+cleanTerminalText(notice))
	}
}

// printEvent shows a room event to the member whose ID is self.
func (sh *shell) printEvent(event service.RoomEvent, self int) {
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
	case service.EventEmote:
		writeLines(sh.events, "* "+cleanTerminalText(event.Username)+" "+cleanTerminalText(event.Body))
	default: // EventSay
		// Clean each field before joining them, so a newline in a message can't
		// start a fake line from someone else.
		writeLines(sh.events, cleanTerminalText(event.Username)+": "+cleanTerminalText(event.Body))
	}
}
