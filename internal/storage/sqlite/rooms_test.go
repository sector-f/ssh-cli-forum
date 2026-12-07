package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestRoomPersistenceAndPermissions(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "rooms.db"))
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

	// Leave ends the presence, so the presence can no longer speak, and Evicted
	// reports false.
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

func TestRoomDataSurvivesStoreReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "persistent-rooms.db")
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
	persisted, err := reopened.GetUserRoom(ctx, "alice")
	if err != nil || persisted.Description != "Still here after restart." {
		t.Fatalf("persisted room = %+v, error = %v", persisted, err)
	}
	items, err := reopened.ListItems(ctx, persisted.ID)
	if err != nil || len(items) != 1 || items[0].Description != "A note left behind." {
		t.Fatalf("persisted items = %+v, error = %v", items, err)
	}
}

func TestEveryMemberGetsARoomAndTheChatRoomExists(t *testing.T) {
	store := openTestStore(t)
	defer store.Close()
	ctx := context.Background()

	// openTestStore inserts users through insertUser, which creates each
	// member's room.
	room, err := store.GetUserRoom(ctx, "Bob")
	if err != nil || room.Owner != "bob" || room.OwnerID != 2 {
		t.Fatalf("bob's room = %+v, error = %v", room, err)
	}
	chat, err := store.GetRoomByID(ctx, service.ChatRoomID)
	if err != nil || chat.OwnerID != 0 || chat.Owner != "" {
		t.Fatalf("chat = %+v, error = %v", chat, err)
	}
	if _, err := store.GetUserRoom(ctx, "nobody"); !errors.Is(err, service.ErrRoomNotFound) {
		t.Fatalf("unknown member's room error = %v, want %v", err, service.ErrRoomNotFound)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO rooms (owner_id, created_at) VALUES (NULL, '')"); err == nil {
		t.Fatal("a second room without an owner was accepted")
	}
}

func TestEmoteReachesTheOthersInTheRoom(t *testing.T) {
	store := openTestStore(t) // 1 alice, 2 bob, 3 admin
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)
	alice, bob := forum.Session(1), forum.Session(2)

	alicePresence, err := alice.JoinRoom(ctx, service.ChatRoomID)
	if err != nil {
		t.Fatal(err)
	}
	defer alicePresence.Leave()
	bobPresence, err := bob.JoinRoom(ctx, service.ChatRoomID)
	if err != nil {
		t.Fatal(err)
	}
	defer bobPresence.Leave()

	if err := alicePresence.Emote(ctx, "  waves  "); err != nil {
		t.Fatal(err)
	}
	// The hub buffers events in order: first bob's arrival, then alice's emote.
	for _, presence := range []*service.Presence{alicePresence, bobPresence} {
		var event service.RoomEvent
		for event = range presence.Events {
			if event.Kind == service.EventEmote {
				break
			}
		}
		if event.Kind != service.EventEmote || event.Username != "alice" || event.Body != "waves" {
			t.Errorf("emote event = %+v, want alice waves", event)
		}
	}

	// Emote validates its text in the same way as Say.
	for text, want := range map[string]error{
		"   ":           service.ErrRoomMessageEmpty,
		"waves\x1b[31m": service.ErrRoomMessageInvalid,
		strings.Repeat("x", service.MessageMaxLength+1): service.ErrRoomMessageTooLong,
	} {
		if err := alicePresence.Emote(ctx, text); !errors.Is(err, want) {
			t.Errorf("Emote(%.12q) = %v, want %v", text, err, want)
		}
	}
	alicePresence.Leave()
	if err := alicePresence.Emote(ctx, "waves"); !errors.Is(err, service.ErrPermissionDenied) {
		t.Errorf("Emote after Leave = %v, want %v", err, service.ErrPermissionDenied)
	}
}
