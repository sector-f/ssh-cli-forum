package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestWorldPersistenceAndPermissions(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "world.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, code := range []string{"alice-invite", "bob-invite"} {
		if _, err := store.db.ExecContext(ctx, "INSERT INTO invites(code, created_at, expires_at) VALUES (?, ?, ?)", code, nowText(), "9999-12-31T23:59:59Z"); err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []struct {
		name string
		code string
		role string
	}{{"alice", "alice-invite", service.RoleMember}, {"bob", "bob-invite", service.RoleMember}} {
		if _, err := store.db.ExecContext(ctx, "INSERT INTO users(username, pubkey, invite_code, role, status, created_at) VALUES (?, x'01', ?, ?, 'active', ?)", user.name, user.code, user.role, nowText()); err != nil {
			t.Fatal(err)
		}
	}

	world := service.NewWorldService(store, store, store)
	alice := world.NewSession(1)
	bob := world.NewSession(2)
	workshop, err := alice.UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}

	// A second SSH session for the same account must not be able to speak
	// in a room that only the first session has entered.
	alicePresence, err := alice.JoinRoom(ctx, workshop.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer alicePresence.Cancel()
	<-alicePresence.Events // alice's own enter event
	otherAliceSession := world.NewSession(1)
	if err := otherAliceSession.Say(ctx, workshop.ID, "ghost message"); err != service.ErrPermissionDenied {
		t.Fatalf("unjoined session Say() error = %v, want permission denied", err)
	}
	if err := alice.Say(ctx, workshop.ID, "hello"); err != nil {
		t.Fatalf("joined session could not speak: %v", err)
	}
	select {
	case message := <-alicePresence.Events:
		if message.Username != "alice" || message.Body != "hello" {
			t.Fatalf("room message = %+v, want alice: hello", message)
		}
	default:
		t.Fatal("joined session did not receive its room message")
	}

	if err := alice.CreateItem(ctx, workshop.ID, "strange device", "A device with unfamiliar markings."); err != nil {
		t.Fatal(err)
	}
	items, err := alice.ListItems(ctx, workshop.ID)
	if err != nil || len(items) != 1 || items[0].Creator != "alice" {
		t.Fatalf("workshop items = %+v, error = %v", items, err)
	}
	if err := bob.SetRoomDescription(ctx, workshop.ID, "Changed by a visitor"); err != service.ErrPermissionDenied {
		t.Fatalf("visitor description update error = %v, want permission denied", err)
	}
	if err := alice.DeleteItem(ctx, workshop.ID, "strange-device"); err != nil {
		t.Fatalf("item creator should be able to remove their item: %v", err)
	}
	items, err = alice.ListItems(ctx, workshop.ID)
	if err != nil || len(items) != 0 {
		t.Fatalf("items after removal = %+v, error = %v", items, err)
	}
}

func TestWorldDataSurvivesStoreReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "persistent-world.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := store.db.ExecContext(ctx, "INSERT INTO invites(code, created_at, expires_at) VALUES('invite', ?, '9999-12-31T23:59:59Z')", nowText()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO users(username, pubkey, invite_code, role, status, created_at) VALUES('alice', x'01', 'invite', 'member', 'active', ?)", nowText()); err != nil {
		t.Fatal(err)
	}
	world := service.NewWorldService(store, store, store)
	alice := world.NewSession(1)
	room, err := alice.UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.SetRoomDescription(ctx, room.ID, "Still here after restart."); err != nil {
		t.Fatal(err)
	}
	if err := alice.CreateItem(ctx, room.ID, "note", "A note left behind."); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.Migrate(); err != nil {
		t.Fatal(err)
	}
	persisted, err := reopened.GetWorldUserRoom(ctx, "alice")
	if err != nil || persisted.Description != "Still here after restart." {
		t.Fatalf("persisted room = %+v, error = %v", persisted, err)
	}
	items, err := reopened.ListWorldItems(ctx, persisted.ID)
	if err != nil || len(items) != 1 || items[0].Description != "A note left behind." {
		t.Fatalf("persisted items = %+v, error = %v", items, err)
	}
}

func TestEveryMemberGetsARoomAndTheCommonsExists(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()

	// openWorldAuthorizationStore inserts users after migrating, so the trigger made their rooms.
	room, err := store.GetWorldUserRoom(ctx, "Bob")
	if err != nil || room.Owner != "bob" || room.OwnerID != 2 || room.Open {
		t.Fatalf("bob's room = %+v, error = %v", room, err)
	}
	commons, err := store.GetWorldRoomByID(ctx, service.WorldCommonsID)
	if err != nil || commons.OwnerID != 0 || commons.Owner != "" || !commons.Open {
		t.Fatalf("commons = %+v, error = %v", commons, err)
	}
	if _, err := store.GetWorldUserRoom(ctx, "nobody"); !errors.Is(err, service.ErrRoomNotFound) {
		t.Fatalf("unknown member's room error = %v, want %v", err, service.ErrRoomNotFound)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO world_rooms (owner_id) VALUES (NULL)"); err == nil {
		t.Fatal("a second room without an owner was accepted")
	}
}

func TestMigrationGivesExistingMembersARoom(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	provider, err := store.migrationProvider()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO invites(code, created_at, expires_at) VALUES('invite', ?, '9999-12-31T23:59:59Z')", nowText()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO users(username, pubkey, invite_code, role, status, created_at) VALUES('alice', x'01', 'invite', 'member', 'active', ?)", nowText()); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	if room, err := store.GetWorldUserRoom(ctx, "alice"); err != nil || room.OwnerID != 1 {
		t.Fatalf("existing member's room = %+v, error = %v", room, err)
	}
}
