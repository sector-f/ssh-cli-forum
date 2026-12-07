package shell

import (
	"context"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// welcome greets the member, says what happened since they were last here, and
// says who is in the chat room.
func (sh *shell) welcome(ctx context.Context) {
	if sh.lastSeen.IsZero() {
		sh.addOutput("Welcome, " + sh.user.Username + ".")
	} else {
		sh.addOutput("Welcome back, " + sh.user.Username + ".")
		sh.addOutput(sh.sinceLine(ctx))
	}
	if people := sh.chatOccupants(ctx); len(people) > 0 {
		verb := " are"
		if len(people) == 1 {
			verb = " is"
		}
		sh.addOutput(joinList(people) + verb + " in /chat now.")
	}
	sh.addOutput("Type 'help' to see what you can do.")
}

// sinceLine says what others did since the member was last here.
func (sh *shell) sinceLine(ctx context.Context) string {
	activity, err := sh.session.ActivitySince(ctx, sh.lastSeen)
	if err != nil {
		return "Error: " + err.Error()
	}
	var parts []string
	if activity.Threads > 0 {
		parts = append(parts, plural(activity.Threads, "new thread", "new threads"))
	}
	if activity.Replies > 0 {
		parts = append(parts, plural(activity.Replies, "reply", "replies"))
	}
	if activity.Conversations > 0 {
		parts = append(parts, plural(activity.Conversations,
			"conversation with new messages", "conversations with new messages"))
	}
	if len(parts) == 0 {
		return "Nothing new since you were last here."
	}
	return "Since you were last here: " + joinList(parts) + "."
}

// chatOccupants lists the other members in the chat room. It returns nobody if
// the member may not enter the chat room.
func (sh *shell) chatOccupants(ctx context.Context) []string {
	if sh.session.CanEnterRoom(ctx, service.ChatRoomID) != nil {
		return nil
	}
	occupants, err := sh.session.Occupants(ctx, service.ChatRoomID)
	if err != nil {
		return nil
	}
	var names []string
	for _, occupant := range occupants {
		if occupant.UserID != sh.user.ID {
			names = append(names, occupant.Username)
		}
	}
	return names
}

// joinList joins items as "a", "a and b", or "a, b, and c".
func joinList(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	}
	return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
}
