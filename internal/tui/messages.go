package tui

import (
	"fmt"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func conversationCommands() []command {
	return []command{
		{
			Name: "reply", Group: "Conversation", Description: "Reply to the current conversation.",
			Handler: commandCallNoArgs(func(m *sessionModel) { m.startConversationReplyInCurrent() }),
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
			Handler:   commandCall(func(m *sessionModel, args []string) { m.startConversationReplyTo(args[0]) }),
		},
	}
}

func completeCurrentDirectory(m *sessionModel, preceding []string, prefix string) ([]completionCandidate, error) {
	return completeDirectory(m.currentLocation().Path())(m, preceding, prefix)
}

func (m *sessionModel) currentConversation() (conversationObject, bool) {
	if m.currentLocation().object == nil {
		return conversationObject{}, false
	}
	conversation, ok := m.currentLocation().object.(conversationObject)
	return conversation, ok
}

// startConversation begins composing a new conversation with the named member. It does not
// move the user: the conversation's path is printed once the message is sent.
func (m *sessionModel) startConversation(args []string) {
	profile, err := m.session.UserProfile(m.ctx, args[0])
	if err != nil {
		m.fail(err)
		return
	}
	if strings.EqualFold(profile.Username, m.user.Username) {
		m.fail(service.ErrConversationWithSelf)
		return
	}
	m.compose = composeConversationSubject
	m.draftConversationRecipient = profile.Username
	m.draftLines = nil
	m.addOutput("Messaging " + profile.Username + ". Enter /cancel at any prompt to abort.")
	m.input.Prompt = m.currentPrompt()
}

func (m *sessionModel) startConversationReplyInCurrent() {
	conversation, ok := m.currentConversation()
	if !ok {
		m.addOutput("'reply' is only available inside a conversation.")
		return
	}
	m.startConversationReply(conversation.id)
}

// startConversationReplyTo starts a reply to the conversation at path, which is normally
// just its ID. Resolving through the filesystem applies the same visibility
// rules as cd, so a conversation that is not listed here cannot be replied to.
func (m *sessionModel) startConversationReplyTo(path string) {
	target, err := m.filesystem().Resolve(m.currentLocation(), path)
	if err != nil {
		m.fail(err)
		return
	}
	conversation, ok := target.object.(conversationObject)
	if !ok {
		m.addOutput(target.Path() + " is not a conversation.")
		return
	}
	m.startConversationReply(conversation.id)
}

func (m *sessionModel) startConversationReply(conversationID int) {
	m.compose = composeConversationReplyBody
	m.draftConversationID = conversationID
	m.draftLines = nil
	m.addOutput("Reply body. Enter a single '.' on a line to send; use /cancel to abort.")
	m.input.Prompt = m.currentPrompt()
}

// finishConversationComposition sends the composed text: either the first message of a new
// conversation or a reply in the current one.
func (m *sessionModel) finishConversationComposition(body string) {
	if strings.TrimSpace(body) == "" {
		m.fail(service.ErrEmptyConversationMessage)
		return
	}
	switch m.compose {
	case composeConversationBody:
		conversationID, err := m.session.StartConversation(m.ctx, m.draftConversationRecipient, m.draftTitle, body)
		if err != nil {
			m.fail(err)
			return
		}
		m.addOutput(fmt.Sprintf("Message sent. Conversation at /self/messages/%d", conversationID))
	case composeConversationReplyBody:
		if err := m.session.SendMessage(m.ctx, m.draftConversationID, body); err != nil {
			m.fail(err)
			return
		}
		// Show the conversation only if the user is already in it; otherwise leave
		// them where they are.
		if current, ok := m.currentConversation(); ok && current.id == m.draftConversationID {
			m.addOutput("Reply sent.")
			m.showCurrent()
		} else {
			m.addOutput(fmt.Sprintf("Reply sent to conversation %d.", m.draftConversationID))
		}
	}
}
