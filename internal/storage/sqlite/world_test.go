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
	addTestUser(t, store, "alice", service.RoleMember)
	addTestUser(t, store, "bob", service.RoleMember)

	forum := service.NewForum(store)
	alice := forum.Session(1)
	bob := forum.Session(2)
	workshop, err := alice.UserRoom(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}

	alicePresence, err := alice.JoinRoom(ctx, workshop.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer alicePresence.Leave()
	<-alicePresence.Events // alice's own enter event
	if err := alicePresence.Say(ctx, "hello"); err != nil {
		t.Fatalf("present member could not speak: %v", err)
	}
	select {
	case message := <-alicePresence.Events:
		if message.Username != "alice" || message.Body != "hello" {
			t.Fatalf("room message = %+v, want alice: hello", message)
		}
	default:
		t.Fatal("present member did not receive its room message")
	}

	// Leaving ends the presence: it can no longer speak, and was not evicted.
	leaving, err := alice.JoinRoom(ctx, workshop.ID)
	if err != nil {
		t.Fatal(err)
	}
	leaving.Leave()
	if err := leaving.Say(ctx, "ghost message"); err != service.ErrPermissionDenied {
		t.Fatalf("Say after Leave error = %v, want permission denied", err)
	}
	if leaving.Evicted() {
		t.Error("a presence that was left on purpose reports it was evicted")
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
	addTestUser(t, store, "alice", service.RoleMember)
	forum := service.NewForum(store)
	alice := forum.Session(1)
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
	if err != nil || room.Owner != "bob" || room.OwnerID != 2 {
		t.Fatalf("bob's room = %+v, error = %v", room, err)
	}
	commons, err := store.GetWorldRoomByID(ctx, service.WorldCommonsID)
	if err != nil || commons.OwnerID != 0 || commons.Owner != "" {
		t.Fatalf("commons = %+v, error = %v", commons, err)
	}
	if _, err := store.GetWorldUserRoom(ctx, "nobody"); !errors.Is(err, service.ErrRoomNotFound) {
		t.Fatalf("unknown member's room error = %v, want %v", err, service.ErrRoomNotFound)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO rooms (owner_id, created_at) VALUES (NULL, '')"); err == nil {
		t.Fatal("a second room without an owner was accepted")
	}
}
