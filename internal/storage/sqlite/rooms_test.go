package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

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
	if alicePresence.Evicted() {
		t.Error("a presence that was left on purpose reports it was evicted")
	}
}
