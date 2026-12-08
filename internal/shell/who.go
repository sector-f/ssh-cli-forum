package shell

import (
	"context"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// who lists the connected members and where each is standing.
func (sh *shell) who(ctx context.Context) {
	members, err := sh.session.Online(ctx)
	if err != nil {
		sh.fail(err)
		return
	}
	var rows [][]string
	for _, member := range members {
		var places []string
		for _, room := range member.Rooms {
			places = append(places, roomPath(room))
		}
		if member.Private {
			places = append(places, "in a private room")
		}
		row := []string{member.Username}
		if len(places) > 0 {
			row = append(row, strings.Join(places, ", "))
		}
		rows = append(rows, row)
	}
	sh.writeColumns(rows)
}

// roomPath returns a room's path in the filesystem.
func roomPath(room service.Room) string {
	if room.ID == service.ChatRoomID {
		return "/chat"
	}
	return "/users/" + room.Owner + "/room"
}
