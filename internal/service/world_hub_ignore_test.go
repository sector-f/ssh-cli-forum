package service

import (
	"context"
	"testing"
)

func drain(ch <-chan WorldMessage) []WorldMessage {
	var out []WorldMessage
	for {
		select {
		case m := <-ch:
			out = append(out, m)
		default:
			return out
		}
	}
}

func TestHubFiltersIgnoredItemsPerUserOnly(t *testing.T) {
	h := NewWorldHub()
	carol := h.JoinIgnoring(context.Background(), 1, 1, 3, "carol", []int{42})
	alice := h.JoinIgnoring(context.Background(), 1, 2, 1, "alice", nil)
	defer carol.Cancel()
	defer alice.Cancel()
	drain(carol.Events)
	drain(alice.Events)

	h.Publish(WorldMessage{Kind: WorldEventSay, RoomID: 1, Username: "[parrot]", Body: "from 42", SourceItemID: 42, fromScript: true})
	h.Publish(WorldMessage{Kind: WorldEventSay, RoomID: 1, Username: "[clock]", Body: "from 43", SourceItemID: 43, fromScript: true})
	h.Publish(WorldMessage{Kind: WorldEventSay, RoomID: 1, Username: "bob", Body: "human"})
	h.Tell(1, "carol", WorldMessage{Kind: WorldEventEmote, RoomID: 1, Body: "whisper from 42", SourceItemID: 42})
	h.Tell(1, "carol", WorldMessage{Kind: WorldEventEmote, RoomID: 1, Body: "whisper from 43", SourceItemID: 43})

	var got []string
	for _, m := range drain(carol.Events) {
		got = append(got, m.Body)
	}
	if want := []string{"from 43", "human", "whisper from 43"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("carol received %q, want %q", got, want)
	}
	if n := len(drain(alice.Events)); n != 3 {
		t.Fatalf("alice received %d messages, want the 3 public ones", n)
	}

	h.SetItemIgnored(3, 42, false)
	h.Publish(WorldMessage{Kind: WorldEventSay, RoomID: 1, Username: "[parrot]", Body: "again", SourceItemID: 42})
	if got := drain(carol.Events); len(got) != 1 {
		t.Fatalf("after unignoring carol received %d messages, want 1", len(got))
	}
}

func TestHubDropsIgnoreSetsWhenTheUserHasNoSubscribers(t *testing.T) {
	h := NewWorldHub()
	first := h.JoinIgnoring(context.Background(), 1, 1, 3, "carol", []int{42})
	second := h.Join(context.Background(), 2, 2, 3, "carol") // second session, another room
	other := h.Join(context.Background(), 1, 3, 1, "alice")
	if len(h.ignores) != 2 {
		t.Fatalf("hub tracks %d users, want 2", len(h.ignores))
	}
	// The second session shares the live list rather than replacing it.
	h.Publish(WorldMessage{Kind: WorldEventSay, RoomID: 2, Body: "x", SourceItemID: 42})
	for _, m := range drain(second.Events) {
		if m.Body == "x" {
			t.Fatal("a second session of the same user did not share the ignore list")
		}
	}
	first.Cancel()
	if h.ignores[3] == nil {
		t.Fatal("list dropped while the user still has a session")
	}
	second.Cancel()
	if _, ok := h.ignores[3]; ok {
		t.Fatal("ignore list kept after the user's last subscriber left")
	}
	// A new connection starts from what it is given, not from stale state.
	again := h.JoinIgnoring(context.Background(), 1, 4, 3, "carol", nil)
	h.Publish(WorldMessage{Kind: WorldEventSay, RoomID: 1, Body: "visible", SourceItemID: 42})
	found := false
	for _, m := range drain(again.Events) {
		found = found || m.Body == "visible"
	}
	if !found {
		t.Fatal("a stale ignore list survived the user's absence")
	}
	again.Cancel()
	other.Cancel()
	if len(h.ignores) != 0 {
		t.Fatalf("hub still tracks %d users with nobody connected", len(h.ignores))
	}
}
