package service

import (
	"context"
	"testing"
	"time"
)

// nextEvent waits for the next event on a subscription; the timeout only bounds a failure.
func nextEvent(t *testing.T, sub WorldSubscription) WorldMessage {
	t.Helper()
	select {
	case m := <-sub.Events:
		return m
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a world event")
		return WorldMessage{}
	}
}

func expectNoEvent(t *testing.T, sub WorldSubscription) {
	t.Helper()
	select {
	case m := <-sub.Events:
		t.Fatalf("unexpected event %+v", m)
	default:
	}
}

func TestWorldHubTracksOccupantsAndDeliversRoomMessages(t *testing.T) {
	hub := NewWorldHub()
	alice := hub.Join(context.Background(), 7, 101, 1, "alice")
	defer alice.Cancel()
	bob := hub.Join(context.Background(), 7, 102, 2, "bob")
	defer bob.Cancel()

	if got := len(alice.Occupants); got != 1 {
		t.Fatalf("alice's initial occupant snapshot has %d entries, want 1", got)
	}
	occupants := hub.Occupants(7)
	if len(occupants) != 2 || occupants[0].Username != "alice" || occupants[1].Username != "bob" {
		t.Fatalf("Occupants() = %+v, want alice and bob", occupants)
	}

	// Drain the enter events published by the joins above.
	nextEvent(t, alice)
	nextEvent(t, alice)
	nextEvent(t, bob)

	message := WorldMessage{RoomID: 7, UserID: 1, Username: "alice", Body: "hello"}
	hub.Publish(message)
	for name, subscription := range map[string]WorldSubscription{"alice": alice, "bob": bob} {
		select {
		case got := <-subscription.Events:
			if got != message {
				t.Errorf("%s received %+v, want %+v", name, got, message)
			}
		default:
			t.Errorf("%s did not receive the room message", name)
		}
	}

	alice.Cancel()
	if got := hub.Occupants(7); len(got) != 1 || got[0].Username != "bob" {
		t.Fatalf("occupants after alice leaves = %+v, want only bob", got)
	}
}

func TestWorldHubCountsUserOnceAcrossMultipleSessions(t *testing.T) {
	hub := NewWorldHub()
	first := hub.Join(context.Background(), 7, 201, 1, "alice")
	second := hub.Join(context.Background(), 7, 202, 1, "alice")
	defer second.Cancel()

	if got := len(hub.Occupants(7)); got != 1 {
		t.Fatalf("duplicate sessions produced %d occupants, want 1", got)
	}
	if !hub.HasSession(7, 202) || hub.HasSession(7, 999) {
		t.Fatal("room membership should be tracked by session, not just user")
	}
	first.Cancel()
	if got := hub.Occupants(7); len(got) != 1 || got[0].UserID != 1 {
		t.Fatal("user should remain present while another session is joined")
	}
}

func TestWorldHubAnnouncesEnterAndLeave(t *testing.T) {
	hub := NewWorldHub()
	alice := hub.Join(context.Background(), 7, 301, 1, "alice")
	defer alice.Cancel()
	if got := nextEvent(t, alice); got.Kind != WorldEventEnter || got.UserID != 1 {
		t.Fatalf("alice's own join event = %+v", got)
	}

	bob := hub.Join(context.Background(), 7, 302, 2, "bob")
	if got := nextEvent(t, alice); got.Kind != WorldEventEnter || got.UserID != 2 || got.Username != "bob" {
		t.Fatalf("event after bob joined = %+v, want bob entering", got)
	}

	bob.Cancel()
	if got := nextEvent(t, alice); got.Kind != WorldEventLeave || got.UserID != 2 {
		t.Fatalf("event after bob left = %+v, want bob leaving", got)
	}
	expectNoEvent(t, alice)
}

func TestWorldHubAnnouncesOnlyFirstEnterAndLastLeave(t *testing.T) {
	hub := NewWorldHub()
	alice := hub.Join(context.Background(), 7, 401, 1, "alice")
	defer alice.Cancel()
	nextEvent(t, alice) // alice's own enter

	first := hub.Join(context.Background(), 7, 402, 2, "bob")
	nextEvent(t, alice) // bob enters
	second := hub.Join(context.Background(), 7, 403, 2, "bob")
	expectNoEvent(t, alice)

	first.Cancel()
	expectNoEvent(t, alice)
	second.Cancel()
	if got := nextEvent(t, alice); got.Kind != WorldEventLeave || got.UserID != 2 {
		t.Fatalf("event after bob's last session left = %+v, want leave", got)
	}
}

// channelClosed drains a subscription's buffered events and reports whether its
// channel is closed.
func channelClosed(t *testing.T, sub WorldSubscription) bool {
	t.Helper()
	for {
		select {
		case _, ok := <-sub.Events:
			if !ok {
				return true
			}
		default:
			return false
		}
	}
}

func TestWorldHubEvictUsersEndsOnlyNamedSubscriptions(t *testing.T) {
	hub := NewWorldHub()
	alice := hub.Join(context.Background(), 7, 501, 1, "alice")
	defer alice.Cancel()
	bob := hub.Join(context.Background(), 7, 502, 2, "bob")
	defer bob.Cancel()
	carol := hub.Join(context.Background(), 8, 503, 3, "carol") // another room
	defer carol.Cancel()

	hub.EvictUsers(7, []int{2, 3, 99}) // carol is in another room; 99 is absent

	if !channelClosed(t, bob) {
		t.Error("bob's events channel is still open after eviction")
	}
	if channelClosed(t, alice) {
		t.Error("alice's events channel was closed, but she was not evicted")
	}
	if channelClosed(t, carol) {
		t.Error("carol's events channel was closed, but she is in another room")
	}
	if got := hub.Occupants(7); len(got) != 1 || got[0].UserID != 1 {
		t.Errorf("occupants after eviction = %+v, want only alice", got)
	}
	if hub.HasSession(7, 502) {
		t.Error("bob's session is still present after eviction")
	}
}

func TestWorldHubEvictionAnnouncesTheLeave(t *testing.T) {
	hub := NewWorldHub()
	alice := hub.Join(context.Background(), 7, 601, 1, "alice")
	defer alice.Cancel()
	bob := hub.Join(context.Background(), 7, 602, 2, "bob")
	defer bob.Cancel()
	for _, kind := range []WorldEventKind{WorldEventEnter, WorldEventEnter} { // her own join, then bob's
		if got := nextEvent(t, alice); got.Kind != kind {
			t.Fatalf("event = %+v, want kind %v", got, kind)
		}
	}

	hub.EvictUsers(7, []int{2})
	if got := nextEvent(t, alice); got.Kind != WorldEventLeave || got.UserID != 2 {
		t.Fatalf("event after eviction = %+v, want bob leaving", got)
	}
}

func TestWorldHubEvictUsersWithNobodyIsANoOp(t *testing.T) {
	hub := NewWorldHub()
	alice := hub.Join(context.Background(), 7, 701, 1, "alice")
	defer alice.Cancel()
	hub.EvictUsers(7, nil)
	hub.EvictUsers(404, []int{1}) // no such room
	if channelClosed(t, alice) {
		t.Fatal("alice was evicted by a no-op")
	}
}
