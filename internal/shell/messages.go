package shell

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// messagesDirectory holds the viewer's own conversations and names each one
// after its ID. It exists only under the viewer's own user directory. It is a
// dynamic directory that loads its children from the database.
type messagesDirectory struct{}

func (messagesDirectory) Commands() []command { return messagesDirectoryCommands() }

// Display lists the conversations in a table and puts the most recently active
// conversation first.
func (d messagesDirectory) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	listings, err := fs.session.ListConversations(ctx)
	if err != nil {
		return "", err
	}
	if len(listings) == 0 {
		return "No conversations.", nil
	}
	rows := [][]string{{"ID", "WITH", "MESSAGES", "LAST ACTIVITY", "SUBJECT"}}
	for _, listing := range listings {
		id := strconv.Itoa(listing.ID)
		if listing.Unread {
			id = "*" + id
		}
		rows = append(rows, []string{
			id, listing.OtherUsername, strconv.Itoa(listing.MessageCount),
			fs.formatTime(listing.LastActivityAt), listing.Subject,
		})
	}
	return strings.Join(columns(rows), "\n"), nil
}

func (d messagesDirectory) ReadDir(ctx context.Context, fs virtualFilesystem) ([]filesystemEntry, error) {
	listings, err := fs.session.ListConversations(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(listings))
	for _, listing := range listings {
		entries = append(entries, filesystemEntry{
			name:   strconv.Itoa(listing.ID),
			object: conversationObject{id: listing.ID},
		})
	}
	return entries, nil
}

func (d messagesDirectory) Lookup(ctx context.Context, fs virtualFilesystem, name string) (filesystemObject, error) {
	id, err := strconv.Atoi(name)
	if err != nil || id < 1 {
		return nil, errNoEnt
	}
	if _, err := fs.session.Conversation(ctx, id); err != nil {
		return nil, err
	}
	return conversationObject{id: id}, nil
}

// conversationObject is one of the viewer's conversations. It stores only the
// conversation's ID.
type conversationObject struct {
	id int
}

func (conversationObject) Commands() []command { return conversationCommands() }

// Display returns the subject and every message.
func (c conversationObject) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	conversation, err := fs.session.Conversation(ctx, c.id)
	if err != nil {
		return "", err
	}

	messages, err := fs.session.ListMessages(ctx, c.id)
	if err != nil {
		return "", err
	}
	if err := fs.session.MarkConversationRead(ctx, c.id); err != nil {
		return "", err
	}

	var content strings.Builder
	separator := strings.Repeat("-", 72)
	fmt.Fprintf(&content, "[%d] %s\n", conversation.ID, conversation.Subject)
	fmt.Fprintf(&content, "Started by %s · %s · %s\n",
		conversation.StartedBy.Username, fs.formatTime(conversation.CreatedAt),
		plural(len(messages), "message", "messages"))
	fmt.Fprintf(&content, "%s\n", separator)
	for _, message := range messages {
		fmt.Fprintf(&content, "%s · %s\n", message.Author.Username, fs.formatTime(message.PostedAt))
		fmt.Fprintf(&content, "%s\n", message.Body)
		fmt.Fprintf(&content, "%s\n", separator)
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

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
