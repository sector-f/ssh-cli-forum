package shell

import (
	"context"
	"fmt"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func conversationCommands() []command {
	return []command{
		{
			Name:        "reply",
			Group:       "Conversation",
			Description: "Reply to the current conversation.",
			Handler:     func(sh *shell, ctx context.Context, _ []string) { sh.startConversationReplyInCurrent(ctx) },
		},
	}
}

// messagesDirectoryCommands lets a member reply to a conversation by its ID
// without first moving into it.
func messagesDirectoryCommands() []command {
	return []command{
		{
			Name:        "reply",
			Group:       "Messages",
			Description: "Reply to a conversation without opening it.",
			Arguments: []commandArgument{
				argument("id", "Conversation to reply to.").completedBy(completeCurrentDirectory),
			},
			Handler: func(sh *shell, ctx context.Context, args []string) {
				sh.startConversationReplyTo(ctx, args[0])
			},
		},
	}
}

func completeCurrentDirectory(
	ctx context.Context,
	sh *shell,
	preceding []string,
	prefix string,
) ([]completionCandidate, error) {
	return completeDirectory(sh.location.Path())(ctx, sh, preceding, prefix)
}

func (sh *shell) currentConversation() (conversationObject, bool) {
	conversation, ok := sh.location.object.(conversationObject)
	return conversation, ok
}

// startConversation starts a new conversation with the named member. It does
// not move the member. Instead, it prints the conversation's path after it sends
// the message.
func (sh *shell) startConversation(ctx context.Context, args []string) {
	profile, err := sh.session.UserProfile(ctx, args[0])
	if err != nil {
		sh.fail(err)
		return
	}
	if strings.EqualFold(profile.Username, sh.user.Username) {
		sh.fail(service.ErrConversationWithSelf)
		return
	}
	sh.addOutput("Messaging " + profile.Username + ".")
	subject, ok := sh.ask("Subject: ", "A subject is required.", service.ValidateTitle)
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	sh.addOutput(composeHint("message"))
	body, ok := sh.readBody()
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	conversationID, err := sh.session.StartConversation(ctx, profile.Username, subject, body)
	if err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput(fmt.Sprintf("Message sent. The conversation is at /self/messages/%d.", conversationID))
}

func (sh *shell) startConversationReplyInCurrent(ctx context.Context) {
	conversation, ok := sh.currentConversation()
	if !ok {
		sh.addOutput("'reply' is only available inside a conversation.")
		return
	}
	sh.startConversationReply(ctx, conversation.id)
}

// startConversationReplyTo replies to the conversation at path, which is
// normally just its ID. It resolves path through the filesystem, which applies
// the same visibility rules as cd, so a member cannot reply to a conversation
// that is not listed here.
func (sh *shell) startConversationReplyTo(ctx context.Context, path string) {
	target, err := sh.fs.Resolve(ctx, sh.location, path)
	if err != nil {
		sh.fail(err)
		return
	}
	conversation, ok := target.object.(conversationObject)
	if !ok {
		sh.addOutput(target.Path() + " is not a conversation.")
		return
	}
	sh.startConversationReply(ctx, conversation.id)
}

func (sh *shell) startConversationReply(ctx context.Context, conversationID int) {
	sh.addOutput(composeHint("message"))
	body, ok := sh.readBody()
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	if err := sh.session.SendMessage(ctx, conversationID, body); err != nil {
		sh.fail(err)
		return
	}
	// If the member is already in the conversation, show it. Otherwise, leave
	// the member where they are.
	if current, ok := sh.currentConversation(); ok && current.id == conversationID {
		sh.addOutput("Reply sent.")
		sh.showCurrent(ctx)
	} else {
		sh.addOutput(fmt.Sprintf("Reply sent to conversation %d.", conversationID))
	}
}
