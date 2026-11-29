package sqlite

import (
	"context"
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

	world := service.NewWorldService(store, store)
	alice := world.NewSession(1)
	bob := world.NewSession(2)
	workshop, err := alice.CreateRoom(ctx, "Workshop", "A shared place to build things.")
	if err != nil {
		t.Fatal(err)
	}
	lounge, err := bob.CreateRoom(ctx, "Community Lounge", "A place to meet.")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.CreateDoor(ctx, workshop.ID, "lounge", lounge.Slug, "workshop"); err != nil {
		t.Fatal(err)
	}
	workshopDoors, err := alice.ListDoors(ctx, workshop.ID)
	if err != nil || len(workshopDoors) != 1 || workshopDoors[0].TargetRoomID != lounge.ID {
		t.Fatalf("workshop doors = %+v, error = %v", workshopDoors, err)
	}
	loungeDoors, err := bob.ListDoors(ctx, lounge.ID)
	if err != nil || len(loungeDoors) != 1 || loungeDoors[0].TargetRoomID != workshop.ID {
		t.Fatalf("lounge doors = %+v, error = %v", loungeDoors, err)
	}

	// A second SSH session for the same account must not be able to speak
	// in a room that only the first session has entered.
	alicePresence, err := alice.JoinRoom(ctx, workshop.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer alicePresence.Cancel()
	// Joining announces alice's own arrival; discard it before checking speech.
	<-alicePresence.Events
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

	if err := bob.CreateItem(ctx, workshop.ID, "strange device", "A device with unfamiliar markings."); err != nil {
		t.Fatal(err)
	}
	items, err := alice.ListItems(ctx, workshop.ID)
	if err != nil || len(items) != 1 || items[0].Creator != "bob" {
		t.Fatalf("workshop items = %+v, error = %v", items, err)
	}
	if err := bob.SetRoomDescription(ctx, workshop.ID, "Changed by a visitor"); err != service.ErrPermissionDenied {
		t.Fatalf("visitor description update error = %v, want permission denied", err)
	}
	if err := bob.CreateDoor(ctx, workshop.ID, "back door", lounge.Slug, "back"); err != service.ErrPermissionDenied {
		t.Fatalf("visitor door creation error = %v, want permission denied", err)
	}
	if err := bob.DeleteItem(ctx, workshop.ID, "strange-device"); err != nil {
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
	world := service.NewWorldService(store, store)
	alice := world.NewSession(1)
	room, err := alice.CreateRoom(ctx, "Persistent Room", "Still here after restart.")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.CreateItem(ctx, room.ID, "note", "A note left behind."); err != nil {
		t.Fatal(err)
	}
	destination, err := alice.CreateRoom(ctx, "Destination", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.CreateDoor(ctx, room.ID, "exit", destination.Slug, "entrance"); err != nil {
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
	persisted, err := reopened.GetWorldRoomBySlug(ctx, "persistent-room")
	if err != nil || persisted.Description != "Still here after restart." {
		t.Fatalf("persisted room = %+v, error = %v", persisted, err)
	}
	items, err := reopened.ListWorldItems(ctx, persisted.ID)
	if err != nil || len(items) != 1 || items[0].Description != "A note left behind." {
		t.Fatalf("persisted items = %+v, error = %v", items, err)
	}

	persistedDoors, err := reopened.ListWorldDoors(ctx, persisted.ID)
	if err != nil || len(persistedDoors) != 1 || persistedDoors[0].TargetRoomSlug != destination.Slug {
		t.Fatalf("persisted doors = %+v, error = %v", persistedDoors, err)
	}
	persistedReturnDoors, err := reopened.ListWorldDoors(ctx, destination.ID)
	if err != nil || len(persistedReturnDoors) != 1 || persistedReturnDoors[0].TargetRoomSlug != persisted.Slug {
		t.Fatalf("persisted reciprocal doors = %+v, error = %v", persistedReturnDoors, err)
	}
}
