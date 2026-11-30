package tui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// testConversationAccess is a fake for a viewer (alice) with three conversations:
// 1 with bob, 2 with carol, 3 with bob.
type testConversationAccess struct {
	service.ConversationAccess
	all      []service.ConversationListing
	messages []service.ConversationMessage
	started  []string
	sent     []sentMessage
}

func newTestConversationAccess() *testConversationAccess {
	return &testConversationAccess{
		all: []service.ConversationListing{
			{DisplayID: 3, Subject: "Again", OtherUsername: "bob"},
			{DisplayID: 2, Subject: "Hi carol", OtherUsername: "carol"},
			{DisplayID: 1, Subject: "Lunch", OtherUsername: "bob"},
		},
		messages: []service.ConversationMessage{
			{Author: service.User{Username: "alice"}, Body: "Fancy lunch?", PostedAt: time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)},
			{Author: service.User{Username: "bob"}, Body: "Sure.", PostedAt: time.Date(2026, 1, 2, 3, 5, 0, 0, time.UTC)},
		},
	}
}

func (a *testConversationAccess) ListConversations(context.Context) ([]service.ConversationListing, error) {
	return a.all, nil
}

func (a *testConversationAccess) ListConversationsWith(_ context.Context, username string) ([]service.ConversationListing, error) {
	var out []service.ConversationListing
	for _, l := range a.all {
		if l.OtherUsername == username {
			out = append(out, l)
		}
	}
	return out, nil
}

func (a *testConversationAccess) GetConversation(_ context.Context, displayID int) (service.Conversation, error) {
	for _, l := range a.all {
		if l.DisplayID == displayID {
			return service.Conversation{
				DisplayID: displayID, Subject: l.Subject, StartedBy: service.User{Username: "alice"},
				CreatedAt: time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC),
			}, nil
		}
	}
	return service.Conversation{}, service.ErrConversationNotFound
}

func (a *testConversationAccess) ListMessages(context.Context, int, int, int) ([]service.ConversationMessage, int, error) {
	return a.messages, len(a.messages), nil
}

func newConversationFS() virtualFilesystem {
	users := &testUserSession{profiles: []service.UserProfile{{Username: "alice"}, {Username: "bob"}, {Username: "carol"}}}
	model := &sessionModel{
		ctx: context.Background(), users: users, conversations: newTestConversationAccess(),
		world: &testWorldAccess{userRoom: service.WorldRoom{ID: 5}},
		user:  service.User{Username: "alice"},
	}
	return virtualFilesystem{model: model, root: &pathNode{object: rootDirectory{currentUsername: "alice"}}}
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
	fs := newConversationFS()
	for _, path := range []string{"/self/messages", "/users/alice/messages"} {
		if got := entryNames(t, fs, path); got != "3 2 1" {
			t.Errorf("%s lists %q, want %q", path, got, "3 2 1")
		}
	}
	if got := entryNames(t, fs, "/self"); got != "room messages" {
		t.Errorf("/self lists %q, want %q", got, "room messages")
	}
}

func TestOtherUsersMessagesShowsOnlySharedConversations(t *testing.T) {
	fs := newConversationFS()
	if got := entryNames(t, fs, "/users/bob/messages"); got != "3 1" {
		t.Errorf("/users/bob/messages lists %q, want only the shared conversations %q", got, "3 1")
	}
	if _, err := fs.Resolve(fs.root, "/users/bob/messages/1"); err != nil {
		t.Errorf("shared conversation did not resolve: %v", err)
	}
	// Conversation 2 is alice's, but it is with carol, so it is not under bob.
	if _, err := fs.Resolve(fs.root, "/users/bob/messages/2"); !errors.Is(err, errNoEnt) {
		t.Errorf("unshared conversation error = %v, want errNoEnt", err)
	}
}

func TestConversationResolvesAndDisplays(t *testing.T) {
	fs := newConversationFS()
	node, err := fs.Resolve(fs.root, "/self/messages/1")
	if err != nil {
		t.Fatal(err)
	}
	conversation, ok := node.object.(conversationObject)
	if !ok || conversation.displayID != 1 {
		t.Fatalf("/self/messages/1 resolved to %#v", node.object)
	}
	content, err := conversation.Display(fs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[1] Lunch", "Started by alice", "2 messages", "Fancy lunch?", "bob · 2026-01-02 03:05"} {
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

// sentMessage records a SendMessage call made through the fake.
type sentMessage struct {
	displayID int
	body      string
}

func (a *testConversationAccess) StartConversation(_ context.Context, other, subject string) (int, error) {
	a.started = append(a.started, other+": "+subject)
	return 4, nil
}

func (a *testConversationAccess) SendMessage(_ context.Context, displayID int, body string) error {
	a.sent = append(a.sent, sentMessage{displayID, body})
	return nil
}

func newDMSession() (*sessionModel, *testConversationAccess) {
	alice := service.User{ID: 1, Username: "alice", Role: service.RoleMember, Status: service.StatusActive}
	access := newTestConversationAccess()
	model := &sessionModel{
		ctx: context.Background(), user: alice, conversations: access,
		users:    &testUserSession{actor: alice, profiles: []service.UserProfile{{Username: "alice"}, {Username: "bob"}}},
		world:    &testWorldAccess{userRoom: service.WorldRoom{ID: 5}},
		location: rootNode(),
	}
	return model, access
}

func typeLines(m *sessionModel, lines ...string) {
	for _, line := range lines {
		m.handleComposition(line)
	}
}

func TestMsgStartsConversationWithoutMovingTheUser(t *testing.T) {
	m, access := newDMSession()
	m.execute("msg bob")
	if m.compose != composeDMSubject {
		t.Fatalf("compose state = %v, want subject prompt", m.compose)
	}
	typeLines(m, "Lunch", "Fancy lunch?", "second line", ".")

	if len(access.started) != 1 || access.started[0] != "bob: Lunch" {
		t.Fatalf("started = %v", access.started)
	}
	if len(access.sent) != 1 || access.sent[0] != (sentMessage{4, "Fancy lunch?\nsecond line"}) {
		t.Fatalf("sent = %+v", access.sent)
	}
	output := strings.Join(m.output, "\n")
	if !strings.Contains(output, "Message sent. Conversation at /self/messages/4") {
		t.Errorf("missing confirmation:\n%s", output)
	}
	if m.currentLocation().Path() != "/" || m.compose != composeNone {
		t.Errorf("user moved to %s or is still composing (%v)", m.currentLocation().Path(), m.compose)
	}
}

func TestMsgRejectsSelfAndUnknownUsers(t *testing.T) {
	m, _ := newDMSession()
	m.execute("msg alice")
	m.execute("msg nobody")
	if m.compose != composeNone {
		t.Fatalf("compose state = %v, want none", m.compose)
	}
	output := strings.Join(m.output, "\n")
	if !strings.Contains(output, service.ErrConversationWithSelf.Error()) || !strings.Contains(output, service.ErrUserNotFound.Error()) {
		t.Errorf("expected self and unknown-user errors:\n%s", output)
	}
}

func TestMsgWithEmptyBodyCreatesNothing(t *testing.T) {
	m, access := newDMSession()
	m.execute("msg bob")
	typeLines(m, "Lunch", ".")
	if len(access.started) != 0 || len(access.sent) != 0 {
		t.Fatalf("empty message created a conversation: %v %v", access.started, access.sent)
	}
	if !strings.Contains(strings.Join(m.output, "\n"), service.ErrEmptyConversationMessage.Error()) {
		t.Errorf("missing empty-message error:\n%s", strings.Join(m.output, "\n"))
	}
}

func TestMsgCanBeCancelled(t *testing.T) {
	m, access := newDMSession()
	m.execute("msg bob")
	typeLines(m, "Lunch", "text", "/cancel")
	if m.compose != composeNone || m.draftDMRecipient != "" || len(access.started) != 0 {
		t.Fatalf("cancel left state behind: compose=%v recipient=%q started=%v", m.compose, m.draftDMRecipient, access.started)
	}
}

func TestReplyInsideConversationSendsToIt(t *testing.T) {
	m, access := newDMSession()
	m.location = &pathNode{name: "1", object: conversationObject{displayID: 1}, parent: rootNode()}
	m.execute("reply")
	typeLines(m, "Sure.", ".")
	if len(access.sent) != 1 || access.sent[0] != (sentMessage{1, "Sure."}) {
		t.Fatalf("sent = %+v", access.sent)
	}

	// Outside a conversation reply is not available.
	m.location = rootNode()
	m.output = nil
	m.execute("reply")
	if m.compose != composeNone {
		t.Fatalf("reply started composing at the root")
	}
}

func TestMessagesDirectoryDisplaysAListing(t *testing.T) {
	fs := newConversationFS()
	fs.model.conversations.(*testConversationAccess).all[0].MessageCount = 7
	content, err := messagesDirectory{owner: "alice"}.Display(fs)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(content, "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[1], "3    bob") || !strings.Contains(lines[1], "7") || !strings.HasSuffix(lines[1], "Again") {
		t.Fatalf("unexpected listing:\n%s", content)
	}

	// Only conversations shared with bob appear in his directory.
	content, err = messagesDirectory{owner: "bob"}.Display(fs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(content, "carol") || !strings.Contains(content, "Lunch") {
		t.Fatalf("bob's listing leaks or omits conversations:\n%s", content)
	}
}

func TestMsgCompletesUsernames(t *testing.T) {
	m, _ := newDMSession()
	m.users = &testUserSession{profiles: []service.UserProfile{{Username: "alice"}, {Username: "alicia"}, {Username: "bob"}}}
	got := displayCompletionCandidates(m.completionOptions([]string{"msg"}, "al"))
	if want := []string{"alice", "alicia"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("msg completion = %v, want %v", got, want)
	}
}

func TestReplyByIDFromMessagesDirectoryDoesNotMoveTheUser(t *testing.T) {
	m, access := newDMSession()
	m.execute("cd /self/messages")
	m.execute("reply 3")
	if m.compose != composeDMReplyBody {
		t.Fatalf("compose state = %v, want reply body", m.compose)
	}
	typeLines(m, "Sounds good.", ".")

	if len(access.sent) != 1 || access.sent[0] != (sentMessage{3, "Sounds good."}) {
		t.Fatalf("sent = %+v", access.sent)
	}
	if m.currentLocation().Path() != "/self/messages" || m.compose != composeNone || m.draftConversationID != 0 {
		t.Errorf("location=%s compose=%v draft=%d", m.currentLocation().Path(), m.compose, m.draftConversationID)
	}
	if !strings.Contains(strings.Join(m.output, "\n"), "Reply sent to conversation 3.") {
		t.Errorf("missing confirmation:\n%s", strings.Join(m.output, "\n"))
	}
}

func TestReplyByIDRejectsUnknownAndNonConversations(t *testing.T) {
	m, access := newDMSession()
	m.execute("cd /self/messages")
	m.execute("reply 99")
	m.execute("reply ..")
	if m.compose != composeNone || len(access.sent) != 0 {
		t.Fatalf("compose=%v sent=%v", m.compose, access.sent)
	}
	output := strings.Join(m.output, "\n")
	if !strings.Contains(output, "no such file or directory") || !strings.Contains(output, "is not a conversation") {
		t.Errorf("expected both errors:\n%s", output)
	}
}

func TestReplyByIDInAnotherUsersDirectoryOnlyReachesSharedConversations(t *testing.T) {
	m, access := newDMSession()
	m.execute("cd /users/bob/messages")
	m.execute("reply 2") // alice's conversation with carol
	if m.compose != composeNone {
		t.Fatalf("reply to a conversation not shared with bob started composing")
	}
	m.execute("reply 1")
	typeLines(m, "Hi.", ".")
	if len(access.sent) != 1 || access.sent[0] != (sentMessage{1, "Hi."}) {
		t.Fatalf("sent = %+v", access.sent)
	}
}

func TestReplyInsideConversationStillShowsIt(t *testing.T) {
	m, _ := newDMSession()
	m.execute("cd /self/messages/1")
	m.execute("reply")
	typeLines(m, "Sure.", ".")
	output := strings.Join(m.output, "\n")
	if !strings.Contains(output, "Reply sent.") || !strings.Contains(output, "Fancy lunch?") {
		t.Errorf("expected confirmation and the conversation:\n%s", output)
	}
	if m.currentLocation().Path() != "/self/messages/1" {
		t.Errorf("location = %s", m.currentLocation().Path())
	}
}

func TestReplyCompletesConversationIDs(t *testing.T) {
	m, _ := newDMSession()
	m.execute("cd /self/messages")
	got := displayCompletionCandidates(m.completionOptions([]string{"reply"}, ""))
	if want := []string{"1", "2", "3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("reply completion = %v, want %v", got, want)
	}
}
