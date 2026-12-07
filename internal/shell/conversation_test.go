package shell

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
	alice, bob := f.model("alice").session, f.model("bob").session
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
func conversationMessages(t *testing.T, m *shell, id int) []string {
	t.Helper()
	messages, err := m.session.ListMessages(context.Background(), id)
	check(t, err)
	var bodies []string
	for _, message := range messages {
		bodies = append(bodies, message.Body)
	}
	return bodies
}

func entryNames(t *testing.T, fs virtualFilesystem, path string) string {
	t.Helper()
	node, err := fs.Resolve(context.Background(), fs.root, path)
	if err != nil {
		t.Fatalf("Resolve(%q): %v", path, err)
	}
	children, err := fs.Children(context.Background(), node)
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
	fs := newConversationForum(t).model("alice").fs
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
	fs := newConversationForum(t).model("alice").fs
	if got := entryNames(t, fs, "/users/bob"); got != "room" {
		t.Errorf("/users/bob lists %q, want only %q", got, "room")
	}
	for _, path := range []string{"/users/bob/messages", "/users/bob/messages/1"} {
		if _, err := fs.Resolve(context.Background(), fs.root, path); !errors.Is(err, errNoEnt) {
			t.Errorf("Resolve(%q) error = %v, want errNoEnt", path, err)
		}
	}
}

func TestConversationResolvesAndDisplays(t *testing.T) {
	fs := newConversationForum(t).model("alice").fs
	node, err := fs.Resolve(context.Background(), fs.root, "/self/messages/1")
	check(t, err)
	conversation, ok := node.object.(conversationObject)
	if !ok || conversation.id != 1 {
		t.Fatalf("/self/messages/1 resolved to %#v", node.object)
	}
	content, err := conversation.Display(context.Background(), fs)
	check(t, err)
	for _, want := range []string{"[1] Lunch", "Started by alice", "2 messages", "Fancy lunch?", "bob · "} {
		if !strings.Contains(content, want) {
			t.Errorf("display is missing %q:\n%s", want, content)
		}
	}
	for _, bad := range []string{"/self/messages/9", "/self/messages/abc", "/self/messages/0"} {
		if _, err := fs.Resolve(context.Background(), fs.root, bad); !errors.Is(err, errNoEnt) && !errors.Is(err, service.ErrConversationNotFound) {
			t.Errorf("Resolve(%q) error = %v, want not found", bad, err)
		}
	}
}

func TestMsgStartsConversationWithoutMovingTheUser(t *testing.T) {
	m := newConversationForum(t).model("alice")
	output := runTyping(m, "msg bob", "Dinner", "Fancy dinner?", "second line", ".")

	if got, want := conversationMessages(t, m, 4), []string{"Fancy dinner?\nsecond line"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("conversation 4 holds %q, want %q", got, want)
	}
	conversation, err := m.session.Conversation(context.Background(), 4)
	check(t, err)
	if conversation.Subject != "Dinner" {
		t.Errorf("subject = %q, want Dinner", conversation.Subject)
	}
	if !strings.Contains(output, "Message sent. The conversation is at /self/messages/4.") {
		t.Errorf("missing confirmation:\n%s", output)
	}
	if m.location.Path() != "/" {
		t.Errorf("user moved to %s", m.location.Path())
	}
}

func TestMsgRejectsSelfAndUnknownUsers(t *testing.T) {
	m := newConversationForum(t).model("alice")
	// The test types nothing, because a refused command must not ask for input.
	output := run(m, "msg alice") + run(m, "msg nobody")
	if !strings.Contains(output, service.ErrConversationWithSelf.Error()) || !strings.Contains(output, service.ErrUserNotFound.Error()) {
		t.Errorf("expected self and unknown-user errors:\n%s", output)
	}
	if strings.Contains(output, "Subject") || strings.Contains(output, "Cancelled") {
		t.Errorf("a refused msg still asked for a subject:\n%s", output)
	}
}

func TestMsgWithEmptyBodyCreatesNothing(t *testing.T) {
	m := newConversationForum(t).model("alice")
	output := runTyping(m, "msg bob", "Dinner", ".")
	if list, err := m.session.ListConversations(context.Background()); err != nil || len(list) != 3 {
		t.Fatalf("empty message created a conversation: %+v (error %v)", list, err)
	}
	if !strings.Contains(output, service.ErrEmptyConversationMessage.Error()) {
		t.Errorf("missing empty-message error:\n%s", output)
	}
}

func TestMsgCanBeCancelled(t *testing.T) {
	m := newConversationForum(t).model("alice")
	output := runTyping(m, "msg bob", "Dinner", "text", "/cancel")
	list, err := m.session.ListConversations(context.Background())
	check(t, err)
	if len(list) != 3 || !strings.Contains(output, "Cancelled.") {
		t.Fatalf("cancel did not stop the message: %d conversations, output %q", len(list), output)
	}
}

func TestMsgAsksForASubjectUntilItGetsOne(t *testing.T) {
	m := newConversationForum(t).model("alice")
	output := runTyping(m, "msg bob", "  ", "Dinner", "hi", ".")
	if !strings.Contains(output, "A subject is required.") {
		t.Errorf("an empty subject was not refused:\n%s", output)
	}
	if got, want := conversationMessages(t, m, 4), []string{"hi"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("conversation 4 holds %q, want %q", got, want)
	}
}

func TestReplyInsideConversationSendsToIt(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "cd /self/messages/1")
	runTyping(m, "reply", "Great.", ".")
	if got, want := conversationMessages(t, m, 1), []string{"Fancy lunch?", "Sure.", "Great."}; !reflect.DeepEqual(got, want) {
		t.Fatalf("conversation 1 holds %q, want %q", got, want)
	}

	// Outside a conversation, reply is not available.
	run(m, "cd /")
	if got := run(m, "reply"); !strings.Contains(got, "Unknown command") {
		t.Fatalf("reply at the root printed %q, want it unknown", got)
	}
}

func TestMessagesDirectoryDisplaysAListing(t *testing.T) {
	content, err := messagesDirectory{}.Display(context.Background(), newConversationForum(t).model("alice").fs)
	check(t, err)
	lines := strings.Split(content, "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[1], "3   bob") || !strings.HasSuffix(lines[1], "Again") || !strings.Contains(lines[3], "2") {
		t.Fatalf("unexpected listing:\n%s", content)
	}
}

func TestMsgCompletesUsernames(t *testing.T) {
	m := newConversationForum(t).model("alice")
	got := candidateNames(m.completionOptions(context.Background(), []string{"msg"}, "al"))
	if want := []string{"alice", "alicia"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("msg completion = %v, want %v", got, want)
	}
}

func TestReplyByIDFromMessagesDirectoryDoesNotMoveTheUser(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "cd /self/messages")
	output := runTyping(m, "reply 3", "Sounds good.", ".")

	if got, want := conversationMessages(t, m, 3), []string{"Lunch again?", "Sounds good."}; !reflect.DeepEqual(got, want) {
		t.Fatalf("conversation 3 holds %q, want %q", got, want)
	}
	if m.location.Path() != "/self/messages" {
		t.Errorf("location = %s", m.location.Path())
	}
	if !strings.Contains(output, "Reply sent to conversation 3.") {
		t.Errorf("missing confirmation:\n%s", output)
	}
}

func TestReplyByIDRejectsUnknownAndNonConversations(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "cd /self/messages")
	output := run(m, "reply 99") + "\n" + run(m, "reply ..")
	if strings.Contains(output, "Reply body") {
		t.Fatalf("a refused reply still asked for a body:\n%s", output)
	}
	if !strings.Contains(output, "no such file or directory") || !strings.Contains(output, "is not a conversation") {
		t.Errorf("expected both errors:\n%s", output)
	}
}

func TestReplyInsideConversationStillShowsIt(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "cd /self/messages/1")
	output := runTyping(m, "reply", "Great.", ".")
	if !strings.Contains(output, "Reply sent.") || !strings.Contains(output, "Fancy lunch?") {
		t.Errorf("expected confirmation and the conversation:\n%s", output)
	}
	if m.location.Path() != "/self/messages/1" {
		t.Errorf("location = %s", m.location.Path())
	}
}

func TestReplyCompletesConversationIDs(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "cd /self/messages")
	got := candidateNames(m.completionOptions(context.Background(), []string{"reply"}, ""))
	if want := []string{"1", "2", "3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("reply completion = %v, want %v", got, want)
	}
}

// unreadIDs lists the conversations the table marks with a star.
func unreadIDs(m *shell) []string {
	var ids []string
	for _, line := range strings.Split(run(m, "show /self/messages"), "\n") {
		if strings.HasPrefix(line, "*") {
			ids = append(ids, strings.Fields(line)[0])
		}
	}
	return ids
}

func TestConversationTableMarksUnreadAndShowClearsIt(t *testing.T) {
	m := newConversationForum(t).model("alice") // bob answered conversation 1
	if got := unreadIDs(m); !reflect.DeepEqual(got, []string{"*1"}) {
		t.Fatalf("unread rows = %v, want [*1]", got)
	}
	run(m, "show /self/messages/1")
	if got := unreadIDs(m); len(got) != 0 {
		t.Errorf("unread rows after reading = %v, want none", got)
	}
}

func TestSendingAMessageDoesNotMarkTheConversationRead(t *testing.T) {
	m := newConversationForum(t).model("alice")
	run(m, "cd /self/messages")
	runTyping(m, "reply 1", "Great.", ".") // doesn't open the conversation
	if got := unreadIDs(m); !reflect.DeepEqual(got, []string{"*1"}) {
		t.Errorf("unread rows after replying = %v, want [*1]", got)
	}
	run(m, "show 1")
	if got := unreadIDs(m); len(got) != 0 {
		t.Errorf("unread rows after the next show = %v, want none", got)
	}
}
