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
			Handler: commandCallNoArgs(func(m *sessionModel) { m.startDMReplyInCurrent() }),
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
			Handler:   commandCall(func(m *sessionModel, args []string) { m.startDMReplyTo(args[0]) }),
		},
	}
}

func completeCurrentDirectory(m *sessionModel, preceding []string, prefix string) ([]completionCandidate, error) {
	if m == nil {
		return nil, nil
	}
	return completeDirectory(m.currentLocation().Path())(m, preceding, prefix)
}

func (m *sessionModel) currentConversation() (conversationObject, bool) {
	if m.currentLocation().object == nil {
		return conversationObject{}, false
	}
	conversation, ok := m.currentLocation().object.(conversationObject)
	return conversation, ok
}

// startDM begins composing a new conversation with the named member. It does not
// move the user: the conversation's path is printed once the message is sent.
func (m *sessionModel) startDM(args []string) {
	profile, err := m.users.GetUserProfileByUsername(m.ctx, args[0])
	if err != nil {
		m.fail(err)
		return
	}
	if strings.EqualFold(profile.Username, m.user.Username) {
		m.fail(service.ErrConversationWithSelf)
		return
	}
	m.compose = composeDMSubject
	m.draftDMRecipient = profile.Username
	m.draftLines = nil
	m.addOutput("Messaging " + profile.Username + ". Enter /cancel at any prompt to abort.")
	m.input.Prompt = m.currentPrompt()
}

func (m *sessionModel) startDMReplyInCurrent() {
	conversation, ok := m.currentConversation()
	if !ok {
		m.addOutput("'reply' is only available inside a conversation.")
		return
	}
	m.startDMReply(conversation.displayID)
}

// startDMReplyTo starts a reply to the conversation at path, which is normally
// just its ID. Resolving through the filesystem applies the same visibility
// rules as cd, so a conversation that is not listed here cannot be replied to.
func (m *sessionModel) startDMReplyTo(path string) {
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
	m.startDMReply(conversation.displayID)
}

func (m *sessionModel) startDMReply(displayID int) {
	m.compose = composeDMReplyBody
	m.draftConversationID = displayID
	m.draftLines = nil
	m.addOutput("Reply body. Enter a single '.' on a line to send; use /cancel to abort.")
	m.input.Prompt = m.currentPrompt()
}

// finishDMComposition sends the composed text: either the first message of a new
// conversation or a reply in the current one.
func (m *sessionModel) finishDMComposition(body string) {
	if strings.TrimSpace(body) == "" {
		m.fail(service.ErrEmptyConversationMessage)
		return
	}
	switch m.compose {
	case composeDMBody:
		displayID, err := m.conversations.StartConversation(m.ctx, m.draftDMRecipient, m.draftTitle)
		if err != nil {
			m.fail(err)
			return
		}
		if err := m.conversations.SendMessage(m.ctx, displayID, body); err != nil {
			m.fail(fmt.Errorf("conversation %d was created but the message was not sent: %w", displayID, err))
			return
		}
		m.addOutput(fmt.Sprintf("Message sent. Conversation at /self/messages/%d", displayID))
	case composeDMReplyBody:
		if err := m.conversations.SendMessage(m.ctx, m.draftConversationID, body); err != nil {
			m.fail(err)
			return
		}
		// Show the conversation only if the user is already in it; otherwise leave
		// them where they are.
		if current, ok := m.currentConversation(); ok && current.displayID == m.draftConversationID {
			m.addOutput("Reply sent.")
			m.showCurrent()
		} else {
			m.addOutput(fmt.Sprintf("Reply sent to conversation %d.", m.draftConversationID))
		}
	}
}
