package sqlite

import (
	"context"
	"errors"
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
	world := service.NewWorldService(store, store)
	session := world.NewSession(1)
	if _, err := session.ListRooms(ctx); err != nil {
		t.Fatalf("active member ListRooms() error = %v", err)
	}

	if _, err := store.db.ExecContext(ctx, "UPDATE users SET status = 'pending' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.ListRooms(ctx); !errors.Is(err, service.ErrInvalidStatus) {
		t.Fatalf("unknown status ListRooms() error = %v, want %v", err, service.ErrInvalidStatus)
	}

	if _, err := store.db.ExecContext(ctx, "UPDATE users SET status = 'active', role = 'moderator' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.ListRooms(ctx); !errors.Is(err, service.ErrInvalidRole) {
		t.Fatalf("unknown role ListRooms() error = %v, want %v", err, service.ErrInvalidRole)
	}

	if _, err := store.db.ExecContext(ctx, "UPDATE users SET status = 'suspended', role = 'member' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.ListRooms(ctx); !errors.Is(err, service.ErrUserSuspended) {
		t.Fatalf("suspended account ListRooms() error = %v, want %v", err, service.ErrUserSuspended)
	}
}

func TestWorldRoomManagementUsesOwnerOrAdminCapability(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()

	ctx := context.Background()
	world := service.NewWorldService(store, store)
	alice := world.NewSession(1)
	bob := world.NewSession(2)
	admin := world.NewSession(3)

	workshop, err := alice.CreateRoom(ctx, "Workshop", "")
	if err != nil {
		t.Fatal(err)
	}
	destination, err := bob.CreateRoom(ctx, "Destination", "")
	if err != nil {
		t.Fatal(err)
	}

	if err := bob.SetRoomDescription(ctx, workshop.ID, "A visitor edit."); !errors.Is(err, service.ErrPermissionDenied) {
		t.Fatalf("visitor SetRoomDescription() error = %v, want %v", err, service.ErrPermissionDenied)
	}
	if err := bob.CreateDoor(ctx, workshop.ID, "door", destination.Slug, "return"); !errors.Is(err, service.ErrPermissionDenied) {
		t.Fatalf("visitor CreateDoor() error = %v, want %v", err, service.ErrPermissionDenied)
	}

	if err := admin.SetRoomDescription(ctx, workshop.ID, "Updated by an administrator."); err != nil {
		t.Fatalf("administrator SetRoomDescription() error = %v", err)
	}
	if err := admin.CreateDoor(ctx, workshop.ID, "admin door", destination.Slug, "admin return"); err != nil {
		t.Fatalf("administrator CreateDoor() error = %v", err)
	}

	if err := bob.CreateItem(ctx, workshop.ID, "note", "An item placed by a visitor."); err != nil {
		t.Fatal(err)
	}
	if err := admin.DeleteItem(ctx, workshop.ID, "note"); err != nil {
		t.Fatalf("administrator DeleteItem() error = %v", err)
	}
}
