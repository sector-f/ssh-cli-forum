package sqlite

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func openWorldAuthorizationStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "world-authorization.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(); err != nil {
		store.Close()
		t.Fatal(err)
	}

	ctx := context.Background()
	for _, user := range []struct {
		username string
		role     string
	}{
		{username: "alice", role: service.RoleMember},
		{username: "bob", role: service.RoleMember},
		{username: "admin", role: service.RoleAdmin},
	} {
		code := user.username + "-invite"
		if _, err := store.db.ExecContext(ctx,
			"INSERT INTO invites (code, created_at, expires_at) VALUES (?, ?, ?)",
			code, nowText(), "9999-12-31T23:59:59Z"); err != nil {
			store.Close()
			t.Fatal(err)
		}
		if _, err := store.db.ExecContext(ctx,
			"INSERT INTO users (username, pubkey, invite_code, role, status, created_at) VALUES (?, x'01', ?, ?, 'active', ?)",
			user.username, code, user.role, nowText()); err != nil {
			store.Close()
			t.Fatal(err)
		}
	}
	return store
}

func TestWorldSessionRejectsUnknownAccountState(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()

	ctx := context.Background()
	world := service.NewWorldService(store, store, store)
	session := world.NewSession(1)
	if _, err := session.Room(ctx, service.WorldCommonsID); err != nil {
		t.Fatalf("active member Room() error = %v", err)
	}

	if _, err := store.db.ExecContext(ctx, "UPDATE users SET status = 'pending' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Room(ctx, service.WorldCommonsID); !errors.Is(err, service.ErrInvalidStatus) {
		t.Fatalf("unknown status Room() error = %v, want %v", err, service.ErrInvalidStatus)
	}

	if _, err := store.db.ExecContext(ctx, "UPDATE users SET status = 'active', role = 'moderator' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Room(ctx, service.WorldCommonsID); !errors.Is(err, service.ErrInvalidRole) {
		t.Fatalf("unknown role Room() error = %v, want %v", err, service.ErrInvalidRole)
	}

	if _, err := store.db.ExecContext(ctx, "UPDATE users SET status = 'suspended', role = 'member' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Room(ctx, service.WorldCommonsID); !errors.Is(err, service.ErrUserSuspended) {
		t.Fatalf("suspended account Room() error = %v, want %v", err, service.ErrUserSuspended)
	}
}

// TestWorldBuildingPermissions checks the permission table for items and descriptions
// in a personal room (alice's, closed) and in the commons (open, no owner).
func TestWorldBuildingPermissions(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()

	ctx := context.Background()
	world := service.NewWorldService(store, store, store)
	sessions := map[string]*service.WorldSession{
		"owner": world.NewSession(1), "stranger": world.NewSession(2), "admin": world.NewSession(3),
	}
	aliceRoom, err := sessions["owner"].UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	rooms := map[string]int{"personal": aliceRoom.ID, "commons": service.WorldCommonsID}

	// want[room][actor] = {place, remove someone else's item, describe}
	type allowed struct{ place, removeOthers, describe bool }
	want := map[string]map[string]allowed{
		"personal": {"owner": {true, true, true}, "stranger": {false, false, false}, "admin": {true, true, true}},
		"commons":  {"owner": {true, false, false}, "stranger": {true, false, false}, "admin": {true, true, true}},
	}
	check := func(t *testing.T, what string, err error, ok bool) {
		t.Helper()
		if ok && err != nil {
			t.Errorf("%s: unexpected error %v", what, err)
		}
		if !ok && err == nil {
			t.Errorf("%s: unexpectedly allowed", what)
		}
	}

	for roomName, roomID := range rooms {
		for actor, session := range sessions {
			t.Run(roomName+"/"+actor, func(t *testing.T) {
				expect := want[roomName][actor]
				check(t, "place", session.CreateItem(ctx, roomID, "mine", "Placed by the actor."), expect.place)
				if expect.place {
					// Removing your own item is always allowed.
					check(t, "remove own", session.DeleteItem(ctx, roomID, "mine"), true)
				}
				check(t, "describe", session.SetRoomDescription(ctx, roomID, "New description."), expect.describe)

				// An item created by a third party, in a room where that is possible.
				placer := sessions["admin"]
				if actor == "admin" {
					placer = sessions["owner"]
				}
				if roomName == "personal" && actor == "owner" {
					placer = sessions["admin"]
				}
				if err := placer.CreateItem(ctx, roomID, "theirs", "Placed by somebody else."); err != nil {
					t.Fatal(err)
				}
				check(t, "remove other's", session.DeleteItem(ctx, roomID, "theirs"), expect.removeOthers)
				if !expect.removeOthers {
					if err := placer.DeleteItem(ctx, roomID, "theirs"); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

func TestStrangerCannotPlaceInClosedRoomWithRoomClosedError(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	world := service.NewWorldService(store, store, store)
	room, err := world.NewSession(1).UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := world.NewSession(2).CreateItem(ctx, room.ID, "note", "A visitor's note."); !errors.Is(err, service.ErrRoomClosed) {
		t.Fatalf("visitor CreateItem() error = %v, want %v", err, service.ErrRoomClosed)
	}
}

func TestRoomHoldsAtMostFiftyItems(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()
	alice := service.NewWorldService(store, store, store).NewSession(1)
	room, err := alice.UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < service.WorldMaxItemsPerRoom; i++ {
		if err := alice.CreateItem(ctx, room.ID, fmt.Sprintf("item %d", i), "An item."); err != nil {
			t.Fatalf("item %d: %v", i, err)
		}
	}
	if err := alice.CreateItem(ctx, room.ID, "one too many", "An item."); !errors.Is(err, service.ErrRoomFull) {
		t.Fatalf("CreateItem() past the cap error = %v, want %v", err, service.ErrRoomFull)
	}
}
