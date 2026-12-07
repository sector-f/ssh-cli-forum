package sqlite

import (
	"context"
	"path/filepath"
	"testing"
)

// A new member's room starts closed to other people's items, because CreateUser
// writes that rule. The shared room has no rule, so it is open to everyone.
func TestNewRoomsAreClosedToItemsAndTheChatRoomIsOpen(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.CreateInvite(ctx, "newcomer-invite", farFuture); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateUser(ctx, "newcomer", []byte("key"), "newcomer-invite", "member"); err != nil {
		t.Fatal(err)
	}

	const stranger = 99
	room, err := store.GetUserRoom(ctx, "newcomer")
	if err != nil {
		t.Fatal(err)
	}
	rule, err := store.Rule(ctx, "room", room.ID, "place")
	if err != nil {
		t.Fatal(err)
	}
	if rule.Allows(stranger) {
		t.Error("a new member's room accepts other people's items, want closed")
	}
	chat, err := store.Rule(ctx, "room", 1, "place")
	if err != nil || !chat.Allows(stranger) {
		t.Errorf("chat rule = %+v, %v, want open to placement", chat, err)
	}
}
