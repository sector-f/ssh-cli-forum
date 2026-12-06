package shell

import (
	"fmt"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func conversationCommands() []command {
	return []command{
		{
			Name: "reply", Group: "Conversation", Description: "Reply to the current conversation.",
			Handler: commandCallNoArgs(func(sh *shell) { sh.startConversationReplyInCurrent() }),
		},
	}
}

// messagesDirectoryCommands lets a member reply to a conversation by its ID
// without first moving into it.
func messagesDirectoryCommands() []command {
	return []command{
		{
			Name: "reply", Group: "Messages", Description: "Reply to a conversation without opening it.",
			Arguments: []commandArgument{argument("id", "Conversation to reply to.").completedBy(completeCurrentDirectory)},
			Handler:   commandCall(func(sh *shell, args []string) { sh.startConversationReplyTo(args[0]) }),
		},
	}
}

func completeCurrentDirectory(sh *shell, preceding []string, prefix string) ([]completionCandidate, error) {
	return completeDirectory(sh.currentLocation().Path())(sh, preceding, prefix)
}

func (sh *shell) currentConversation() (conversationObject, bool) {
	if sh.currentLocation().object == nil {
		return conversationObject{}, false
	}
	conversation, ok := sh.currentLocation().object.(conversationObject)
	return conversation, ok
}

// startConversation writes a new conversation with the named member. It does not
// move the user: the conversation's path is printed once the message is sent.
func (sh *shell) startConversation(args []string) {
	profile, err := sh.session.UserProfile(sh.ctx, args[0])
	if err != nil {
		sh.fail(err)
		return
	}
	if strings.EqualFold(profile.Username, sh.user.Username) {
		sh.fail(service.ErrConversationWithSelf)
		return
	}
	sh.addOutput("Messaging " + profile.Username + ". Enter /cancel at any prompt to abort.")
	subject, ok := sh.ask("Subject: ", "A subject is required.")
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	sh.addOutput("Message body. Enter a single '.' on a line to send; use /cancel to abort.")
	body, ok := sh.readBody()
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	conversationID, err := sh.session.StartConversation(sh.ctx, profile.Username, subject, body)
	if err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput(fmt.Sprintf("Message sent. Conversation at /self/messages/%d", conversationID))
}

func (sh *shell) startConversationReplyInCurrent() {
	conversation, ok := sh.currentConversation()
	if !ok {
		sh.addOutput("'reply' is only available inside a conversation.")
		return
	}
	sh.startConversationReply(conversation.id)
}

// startConversationReplyTo replies to the conversation at path, which is normally
// just its ID. Resolving through the filesystem applies the same visibility
// rules as cd, so a conversation that is not listed here cannot be replied to.
func (sh *shell) startConversationReplyTo(path string) {
	target, err := sh.filesystem().Resolve(sh.currentLocation(), path)
	if err != nil {
		sh.fail(err)
		return
	}
	conversation, ok := target.object.(conversationObject)
	if !ok {
		sh.addOutput(target.Path() + " is not a conversation.")
		return
	}
	sh.startConversationReply(conversation.id)
}

func (sh *shell) startConversationReply(conversationID int) {
	sh.addOutput("Reply body. Enter a single '.' on a line to send; use /cancel to abort.")
	body, ok := sh.readBody()
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	if err := sh.session.SendMessage(sh.ctx, conversationID, body); err != nil {
		sh.fail(err)
		return
	}
	// Show the conversation only if the user is already in it; otherwise leave
	// them where they are.
	if current, ok := sh.currentConversation(); ok && current.id == conversationID {
		sh.addOutput("Reply sent.")
		sh.showCurrent()
	} else {
		sh.addOutput(fmt.Sprintf("Reply sent to conversation %d.", conversationID))
	}
}
