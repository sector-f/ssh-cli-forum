package service

import (
	"context"
	"testing"
)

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

	// Drain the enter events produced by joining.
	drainWorldEvents(alice.Events)
	drainWorldEvents(bob.Events)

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
	if hub.HasUser(7, 1) {
		t.Fatal("alice remained present after leaving")
	}
	if got := len(hub.Occupants(7)); got != 1 {
		t.Fatalf("occupant count after alice leaves = %d, want 1", got)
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
	if !hub.HasUser(7, 1) {
		t.Fatal("user should remain present while another session is joined")
	}
}

func drainWorldEvents(events <-chan WorldMessage) []WorldMessage {
	var got []WorldMessage
	for {
		select {
		case message, ok := <-events:
			if !ok {
				return got
			}
			got = append(got, message)
		default:
			return got
		}
	}
}

func TestWorldHubAnnouncesEnterAndLeaveOncePerUser(t *testing.T) {
	hub := NewWorldHub()
	alice := hub.Join(context.Background(), 7, 301, 1, "alice")
	defer alice.Cancel()
	drainWorldEvents(alice.Events)

	bob := hub.Join(context.Background(), 7, 302, 2, "bob")
	events := drainWorldEvents(alice.Events)
	if len(events) != 1 || events[0].Kind != WorldEventEnter || events[0].Username != "bob" {
		t.Fatalf("alice saw %+v, want one enter event for bob", events)
	}

	// A second connection for bob must not announce again.
	bob2 := hub.Join(context.Background(), 7, 303, 2, "bob")
	if events := drainWorldEvents(alice.Events); len(events) != 0 {
		t.Fatalf("second connection announced %+v, want nothing", events)
	}

	// Closing one of bob's two connections is not a leave.
	bob.Cancel()
	if events := drainWorldEvents(alice.Events); len(events) != 0 {
		t.Fatalf("partial disconnect announced %+v, want nothing", events)
	}

	bob2.Cancel()
	events = drainWorldEvents(alice.Events)
	if len(events) != 1 || events[0].Kind != WorldEventLeave || events[0].Username != "bob" {
		t.Fatalf("alice saw %+v, want one leave event for bob", events)
	}
}
