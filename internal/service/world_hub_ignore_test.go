package service

import (
	"context"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/script"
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

// UnignoreItem reports whether the item had been ignored, and only touches the
// hub's live list when something was actually removed.
func TestUnignoreItemReportsWhetherItWasIgnored(t *testing.T) {
	k := newKit(t)
	k.store.addRoom(1, "Workshop", kitAlice)
	src := k.script(&fakeScript{run: func(ev script.Event, out script.Emitter) error {
		if ev.Kind == "say" {
			out.Say("squawk")
		}
		return nil
	}})
	k.store.addItem(1, 10, "parrot", kitBob, src)
	ctx := context.Background()
	carol := sessionFor(k, kitCarol, 77)
	sub, err := carol.JoinRoom(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	k.pump()
	heard := func() int { k.say(1, "alice", "hi"); return len(scriptLines(sub)) }

	if was, err := carol.UnignoreItem(ctx, 1, "parrot"); err != nil || was {
		t.Fatalf("UnignoreItem(never ignored) = %v, %v; want false, nil", was, err)
	}
	if err := carol.IgnoreItem(ctx, 1, "parrot"); err != nil {
		t.Fatal(err)
	}
	if heard() != 0 {
		t.Fatal("carol still hears an ignored item")
	}
	if was, err := carol.UnignoreItem(ctx, 1, "parrot"); err != nil || !was {
		t.Fatalf("UnignoreItem(ignored) = %v, %v; want true, nil", was, err)
	}
	if heard() != 1 {
		t.Fatal("carol does not hear the item after unignoring it")
	}
	if was, err := carol.UnignoreItem(ctx, 1, "parrot"); err != nil || was {
		t.Fatalf("second UnignoreItem = %v, %v; want false, nil", was, err)
	}
	if _, err := carol.UnignoreItem(ctx, 1, "nothing"); err != ErrItemNotFound {
		t.Fatalf("UnignoreItem(missing) = %v, want ErrItemNotFound", err)
	}

	// Nothing changed in the store, so the live list is left alone: a stale live
	// entry (injected here) is not silently cleared by a no-op unignore.
	k.hub.SetItemIgnored(kitCarol, 10, true)
	if was, err := carol.UnignoreItem(ctx, 1, "parrot"); err != nil || was {
		t.Fatalf("UnignoreItem with no stored ignore = %v, %v; want false, nil", was, err)
	}
	if heard() != 0 {
		t.Fatal("a no-op unignore changed the hub's live list")
	}
}
