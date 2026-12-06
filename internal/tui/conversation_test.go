package tui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// newConversationForum gives alice three conversations: 1 with bob (alice asks
// "Fancy lunch?", bob answers "Sure."), 2 with carol and 3 with bob.
func newConversationForum(t *testing.T) testForum {
	t.Helper()
	f := newTestForum(t, "alice", "bob", "carol", "alicia")
	ctx := context.Background()
	alice, bob := f.conversations.NewSession(f.model("alice").user.ID), f.conversations.NewSession(f.model("bob").user.ID)
	id, err := alice.StartConversation(ctx, "bob", "Lunch", "Fancy lunch?")
	check(t, err)
	check(t, bob.SendMessage(ctx, id, "Sure."))
	_, err = alice.StartConversation(ctx, "carol", "Hi carol", "Hello")
	check(t, err)
	_, err = alice.StartConversation(ctx, "bob", "Again", "Lunch again?")
	check(t, err)
	return f
}

// conversationMessages returns the message bodies of one of alice's conversations.
func conversationMessages(t *testing.T, m *sessionModel, id int) []string {
	t.Helper()
	messages, _, err := m.conversations.ListMessages(m.ctx, id, 1, 100)
	check(t, err)
	var bodies []string
	for _, message := range messages {
		bodies = append(bodies, message.Body)
	}
	return bodies
}

func entryNames(t *testing.T, fs virtualFilesystem, path string) string {
	t.Helper()
	node, err := fs.Resolve(fs.root, path)
	if err != nil {
		t.Fatalf("Resolve(%q): %v", path, err)
	}
	children, err := fs.Children(node)
	if err != nil {
		t.Fatalf("Children(%q): %v", path, err)
	}
	var names []string
	for _, child := range children {
		names = append(names, child.name)
	}
	return strings.Join(names, " ")
}

func TestMessagesDirectoryListsOwnConversations(t *testing.T) {
	fs := newConversationForum(t).model("alice").filesystem()
	for _, path := range []string{"/self/messages", "/users/alice/messages"} {
		if got := entryNames(t, fs, path); got != "3 2 1" {
			t.Errorf("%s lists %q, want %q", path, got, "3 2 1")
		}
	}
	if got := entryNames(t, fs, "/self"); got != "room messages" {
		t.Errorf("/self lists %q, want %q", got, "room messages")
	}
}

func TestOtherUsersHaveNoMessagesDirectory(t *testing.T) {
	fs := newConversationForum(t).model("alice").filesystem()
	if got := entryNames(t, fs, "/users/bob"); got != "room" {
		t.Errorf("/users/bob lists %q, want only %q", got, "room")
	}
	for _, path := range []string{"/users/bob/messages", "/users/bob/messages/1"} {
		if _, err := fs.Resolve(fs.root, path); !errors.Is(err, errNoEnt) {
			t.Errorf("Resolve(%q) error = %v, want errNoEnt", path, err)
		}
	}
}

func TestConversationResolvesAndDisplays(t *testing.T) {
	fs := newConversationForum(t).model("alice").filesystem()
	node, err := fs.Resolve(fs.root, "/self/messages/1")
	check(t, err)
	conversation, ok := node.object.(conversationObject)
	if !ok || conversation.id != 1 {
		t.Fatalf("/self/messages/1 resolved to %#v", node.object)
	}
	content, err := conversation.Display(fs)
	check(t, err)
	for _, want := range []string{"[1] Lunch", "Started by alice", "2 messages", "Fancy lunch?", "bob · "} {
		if !strings.Contains(content, want) {
			t.Errorf("display is missing %q:\n%s", want, content)
		}
	}
	for _, bad := range []string{"/self/messages/9", "/self/messages/abc", "/self/messages/0"} {
		if _, err := fs.Resolve(fs.root, bad); !errors.Is(err, errNoEnt) && !errors.Is(err, service.ErrConversationNotFound) {
			t.Errorf("Resolve(%q) error = %v, want not found", bad, err)
		}
	}
}

func TestMsgStartsConversationWithoutMovingTheUser(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "msg bob")
	if m.compose != composeDMSubject {
		t.Fatalf("compose state = %v, want subject prompt", m.compose)
	}
	output := compose(m, "Dinner", "Fancy dinner?", "second line", ".")

	if got, want := conversationMessages(t, m, 4), []string{"Fancy dinner?\nsecond line"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("conversation 4 holds %q, want %q", got, want)
	}
	conversation, err := m.conversations.GetConversation(m.ctx, 4)
	check(t, err)
	if conversation.Subject != "Dinner" {
		t.Errorf("subject = %q, want Dinner", conversation.Subject)
	}
	if !strings.Contains(output, "Message sent. Conversation at /self/messages/4") {
		t.Errorf("missing confirmation:\n%s", output)
	}
	if m.currentLocation().Path() != "/" || m.compose != composeNone {
		t.Errorf("user moved to %s or is still composing (%v)", m.currentLocation().Path(), m.compose)
	}
}

func TestMsgRejectsSelfAndUnknownUsers(t *testing.T) {
	m := newConversationForum(t).model("alice")
	output := run(m, "msg alice") + run(m, "msg nobody")
	if m.compose != composeNone {
		t.Fatalf("compose state = %v, want none", m.compose)
	}
	if !strings.Contains(output, service.ErrConversationWithSelf.Error()) || !strings.Contains(output, service.ErrUserNotFound.Error()) {
		t.Errorf("expected self and unknown-user errors:\n%s", output)
	}
}

func TestMsgWithEmptyBodyCreatesNothing(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "msg bob")
	output := compose(m, "Dinner", ".")
	if list, err := m.conversations.ListConversations(m.ctx); err != nil || len(list) != 3 {
		t.Fatalf("empty message created a conversation: %+v (error %v)", list, err)
	}
	if !strings.Contains(output, service.ErrEmptyConversationMessage.Error()) {
		t.Errorf("missing empty-message error:\n%s", output)
	}
}

func TestMsgCanBeCancelled(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "msg bob")
	compose(m, "Dinner", "text", "/cancel")
	list, err := m.conversations.ListConversations(m.ctx)
	check(t, err)
	if m.compose != composeNone || m.draftDMRecipient != "" || len(list) != 3 {
		t.Fatalf("cancel left state behind: compose=%v recipient=%q conversations=%d", m.compose, m.draftDMRecipient, len(list))
	}
}

func TestReplyInsideConversationSendsToIt(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "cd /self/messages/1")
	run(m, "reply")
	compose(m, "Great.", ".")
	if got, want := conversationMessages(t, m, 1), []string{"Fancy lunch?", "Sure.", "Great."}; !reflect.DeepEqual(got, want) {
		t.Fatalf("conversation 1 holds %q, want %q", got, want)
	}

	// Outside a conversation reply is not available.
	run(m, "cd /")
	run(m, "reply")
	if m.compose != composeNone {
		t.Fatalf("reply started composing at the root")
	}
}

func TestMessagesDirectoryDisplaysAListing(t *testing.T) {
	content, err := messagesDirectory{}.Display(newConversationForum(t).model("alice").filesystem())
	check(t, err)
	lines := strings.Split(content, "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[1], "3    bob") || !strings.HasSuffix(lines[1], "Again") || !strings.Contains(lines[3], "2") {
		t.Fatalf("unexpected listing:\n%s", content)
	}
}

func TestMsgCompletesUsernames(t *testing.T) {
	m := newConversationForum(t).model("alice")
	got := displayCompletionCandidates(m.completionOptions([]string{"msg"}, "al"))
	if want := []string{"alice", "alicia"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("msg completion = %v, want %v", got, want)
	}
}

func TestReplyByIDFromMessagesDirectoryDoesNotMoveTheUser(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "cd /self/messages")
	run(m, "reply 3")
	if m.compose != composeDMReplyBody {
		t.Fatalf("compose state = %v, want reply body", m.compose)
	}
	output := compose(m, "Sounds good.", ".")

	if got, want := conversationMessages(t, m, 3), []string{"Lunch again?", "Sounds good."}; !reflect.DeepEqual(got, want) {
		t.Fatalf("conversation 3 holds %q, want %q", got, want)
	}
	if m.currentLocation().Path() != "/self/messages" || m.compose != composeNone || m.draftConversationID != 0 {
		t.Errorf("location=%s compose=%v draft=%d", m.currentLocation().Path(), m.compose, m.draftConversationID)
	}
	if !strings.Contains(output, "Reply sent to conversation 3.") {
		t.Errorf("missing confirmation:\n%s", output)
	}
}

func TestReplyByIDRejectsUnknownAndNonConversations(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "cd /self/messages")
	output := run(m, "reply 99") + "\n" + run(m, "reply ..")
	if m.compose != composeNone {
		t.Fatalf("compose=%v", m.compose)
	}
	if !strings.Contains(output, "no such file or directory") || !strings.Contains(output, "is not a conversation") {
		t.Errorf("expected both errors:\n%s", output)
	}
}

func TestReplyInsideConversationStillShowsIt(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "cd /self/messages/1")
	run(m, "reply")
	output := compose(m, "Great.", ".")
	if !strings.Contains(output, "Reply sent.") || !strings.Contains(output, "Fancy lunch?") {
		t.Errorf("expected confirmation and the conversation:\n%s", output)
	}
	if m.currentLocation().Path() != "/self/messages/1" {
		t.Errorf("location = %s", m.currentLocation().Path())
	}
}

func TestReplyCompletesConversationIDs(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "cd /self/messages")
	got := displayCompletionCandidates(m.completionOptions([]string{"reply"}, ""))
	if want := []string{"1", "2", "3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("reply completion = %v, want %v", got, want)
	}
}
