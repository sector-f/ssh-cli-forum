package tui

import (
	"context"
	"errors"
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
