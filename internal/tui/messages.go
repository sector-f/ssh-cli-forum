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
			Handler: commandCallNoArgs(func(m *sessionModel) { m.startDMReply() }),
		},
	}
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

func (m *sessionModel) startDMReply() {
	if _, ok := m.currentConversation(); !ok {
		m.addOutput("'reply' is only available inside a conversation.")
		return
	}
	m.compose = composeDMReplyBody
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
		conversation, ok := m.currentConversation()
		if !ok {
			m.fail(fmt.Errorf("reply is only available inside a conversation"))
			return
		}
		if err := m.conversations.SendMessage(m.ctx, conversation.displayID, body); err != nil {
			m.fail(err)
			return
		}
		m.addOutput("Reply sent.")
		m.showCurrent()
	}
}
