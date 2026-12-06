package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// Users from openWorldAuthorizationStore: alice=1, bob=2, admin=3.
func TestConversationsUseTheirRealIDAndAlwaysStartNew(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	conversations := service.NewConversationService(store, store)
	alice, bob := conversations.NewSession(1), conversations.NewSession(2)

	other, err := bob.StartConversation(ctx, "admin", "Unrelated", "hi admin")
	if err != nil || other != 1 {
		t.Fatalf("bob's first conversation = %d, %v; want ID 1", other, err)
	}
	first, err := alice.StartConversation(ctx, "bob", "Lunch", "lunch?")
	if err != nil {
		t.Fatal(err)
	}
	second, err := alice.StartConversation(ctx, "bob", "Lunch", "lunch?")
	if err != nil {
		t.Fatal(err)
	}
	if first != 2 || second != 3 {
		t.Fatalf("alice's conversation IDs = %d, %d; want 2, 3", first, second)
	}

	// Both members see the same ID, newest first.
	for name, session := range map[string]*service.ConversationSession{"alice": alice, "bob": bob} {
		list, err := session.ListConversations(ctx)
		if err != nil {
			t.Fatal(err)
		}
		wantLen := 2
		if name == "bob" {
			wantLen = 3
		}
		if len(list) != wantLen || list[0].ID != 3 || list[1].ID != 2 {
			t.Fatalf("%s's conversations = %+v; want IDs starting 3, 2", name, list)
		}
		if list[0].MessageCount != 1 {
			t.Errorf("%s: new conversation has %d messages, want its first message", name, list[0].MessageCount)
		}
	}
}

func TestConversationIsPrivateToItsMembers(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	conversations := service.NewConversationService(store, store)
	alice, bob, admin := conversations.NewSession(1), conversations.NewSession(2), conversations.NewSession(3)

	id, err := alice.StartConversation(ctx, "bob", "Secret", "first")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.SendMessage(ctx, id, "hello bob"); err != nil {
		t.Fatal(err)
	}
	if err := bob.SendMessage(ctx, id, "hello alice"); err != nil {
		t.Fatalf("member bob could not reply: %v", err)
	}

	// Admin is not a member, so conversation 1 is not theirs: it does not exist for them.
	if _, err := admin.GetConversation(ctx, id); !errors.Is(err, service.ErrConversationNotFound) {
		t.Errorf("admin GetConversation error = %v, want %v", err, service.ErrConversationNotFound)
	}
	if err := admin.SendMessage(ctx, id, "intruding"); !errors.Is(err, service.ErrConversationNotFound) {
		t.Errorf("admin SendMessage error = %v, want %v", err, service.ErrConversationNotFound)
	}
	if _, _, err := admin.ListMessages(ctx, id, 1, 10); !errors.Is(err, service.ErrConversationNotFound) {
		t.Errorf("admin ListMessages error = %v, want %v", err, service.ErrConversationNotFound)
	}

	messages, total, err := alice.ListMessages(ctx, id, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(messages) != 3 || messages[0].Body != "first" || messages[1].Author.Username != "alice" || messages[2].Body != "hello alice" {
		t.Fatalf("messages = %+v (total %d)", messages, total)
	}
	conversation, err := bob.GetConversation(ctx, id)
	if err != nil || conversation.Subject != "Secret" || conversation.StartedBy.Username != "alice" {
		t.Fatalf("bob's conversation = %+v, %v", conversation, err)
	}

	// A suspended account can no longer read its conversations.
	if _, err := store.db.ExecContext(ctx, "UPDATE users SET status = 'suspended' WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	if _, err := bob.ListConversations(ctx); !errors.Is(err, service.ErrUserSuspended) {
		t.Errorf("suspended bob error = %v, want %v", err, service.ErrUserSuspended)
	}
}

func TestConversationInputValidation(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	alice := service.NewConversationService(store, store).NewSession(1)

	if _, err := alice.StartConversation(ctx, "alice", "Notes", "hi"); !errors.Is(err, service.ErrConversationWithSelf) {
		t.Errorf("self conversation error = %v", err)
	}
	if _, err := alice.StartConversation(ctx, "nobody", "Hi", "hi"); !errors.Is(err, service.ErrUserNotFound) {
		t.Errorf("unknown user error = %v", err)
	}
	if _, err := alice.StartConversation(ctx, "bob", "  ", "hi"); !errors.Is(err, service.ErrEmptyConversationSubject) {
		t.Errorf("empty subject error = %v", err)
	}
	if _, err := alice.StartConversation(ctx, "bob", "Hi", " \n"); !errors.Is(err, service.ErrEmptyConversationMessage) {
		t.Errorf("empty first message error = %v", err)
	}
	if list, err := alice.ListConversations(ctx); err != nil || len(list) != 0 {
		t.Errorf("a rejected first message left conversations %+v (error %v)", list, err)
	}
	id, err := alice.StartConversation(ctx, "bob", "Hi", "hello")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.SendMessage(ctx, id, " \n"); !errors.Is(err, service.ErrEmptyConversationMessage) {
		t.Errorf("empty message error = %v", err)
	}
}
