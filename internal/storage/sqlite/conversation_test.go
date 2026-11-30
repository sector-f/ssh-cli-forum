package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// Users from openWorldAuthorizationStore: alice=1, bob=2, admin=3.
func TestConversationDisplayIDsArePerUserAndAlwaysNew(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	conversations := service.NewConversationService(store, store)
	alice, bob, admin := conversations.NewSession(1), conversations.NewSession(2), conversations.NewSession(3)

	// Bob already has a conversation with admin, so his numbering is ahead of alice's.
	if id, err := bob.StartConversation(ctx, "admin", "Unrelated"); err != nil || id != 1 {
		t.Fatalf("bob's first conversation = %d, %v; want 1", id, err)
	}
	first, err := alice.StartConversation(ctx, "bob", "Lunch")
	if err != nil {
		t.Fatal(err)
	}
	second, err := alice.StartConversation(ctx, "bob", "Lunch")
	if err != nil {
		t.Fatal(err)
	}
	if first != 1 || second != 2 {
		t.Fatalf("alice's display IDs = %d, %d; want 1, 2", first, second)
	}

	list, err := bob.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("bob has %d conversations, want 3", len(list))
	}
	with, err := bob.ListConversationsWith(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(with) != 2 || with[0].DisplayID != 3 || with[1].DisplayID != 2 || with[0].OtherUsername != "alice" {
		t.Fatalf("bob's conversations with alice = %+v; want bob's own IDs 3 and 2", with)
	}
	if adminWithAlice, err := admin.ListConversationsWith(ctx, "alice"); err != nil || len(adminWithAlice) != 0 {
		t.Fatalf("admin's conversations with alice = %+v, %v; want none", adminWithAlice, err)
	}
}

func TestConversationIsPrivateToItsMembers(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	conversations := service.NewConversationService(store, store)
	alice, bob, admin := conversations.NewSession(1), conversations.NewSession(2), conversations.NewSession(3)

	id, err := alice.StartConversation(ctx, "bob", "Secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.SendMessage(ctx, id, "hello bob"); err != nil {
		t.Fatal(err)
	}
	if err := bob.SendMessage(ctx, 1, "hello alice"); err != nil {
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
	if total != 2 || len(messages) != 2 || messages[0].Author.Username != "alice" || messages[1].Body != "hello alice" {
		t.Fatalf("messages = %+v (total %d)", messages, total)
	}
	conversation, err := bob.GetConversation(ctx, 1)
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

	if _, err := alice.StartConversation(ctx, "alice", "Notes"); !errors.Is(err, service.ErrConversationWithSelf) {
		t.Errorf("self conversation error = %v", err)
	}
	if _, err := alice.StartConversation(ctx, "nobody", "Hi"); !errors.Is(err, service.ErrUserNotFound) {
		t.Errorf("unknown user error = %v", err)
	}
	if _, err := alice.StartConversation(ctx, "bob", "  "); !errors.Is(err, service.ErrEmptyConversationSubject) {
		t.Errorf("empty subject error = %v", err)
	}
	id, err := alice.StartConversation(ctx, "bob", "Hi")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.SendMessage(ctx, id, " \n"); !errors.Is(err, service.ErrEmptyConversationMessage) {
		t.Errorf("empty message error = %v", err)
	}
}
