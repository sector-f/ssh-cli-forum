package service

import (
	"strings"
	"testing"
)

// Notices: telling an author that their script was switched off.

const noticeRoom = 1

func noticeKit(t *testing.T) (*kit, string) {
	t.Helper()
	k := newKit(t, func(c *WorldScriptConfig) { c.MaxConsecutiveTimeouts = 1 })
	k.store.addRoom(noticeRoom, "Workshop", kitAlice) // alice owns the room
	src := k.script(&fakeScript{run: byText})
	return k, src
}

func trip(k *kit) { k.say(noticeRoom, "alice", "timeout") }

func hasNotice(texts []string, want ...string) bool {
	for _, text := range texts {
		ok := true
		for _, w := range want {
			ok = ok && strings.Contains(text, w)
		}
		if ok {
			return true
		}
	}
	return false
}

// The notice goes to the script's last editor, not to the item's creator, when they differ.
func TestTripNoticeGoesToTheAuthorNotTheCreator(t *testing.T) {
	k, src := noticeKit(t)
	k.store.addItem(noticeRoom, 10, "parrot", kitBob, src) // bob made it...
	k.store.item(10).ScriptAuthorID = kitCarol             // ...carol last edited it
	k.join(noticeRoom, "alice")
	trip(k)

	all, _ := k.store.noticesFor(kitCarol)
	if len(all) != 1 || !hasNotice(all, `Your script on "parrot" in Workshop was switched off: `, "consecutive timeouts", "'script enable parrot'") {
		t.Fatalf("carol's notices = %q", all)
	}
	if bobs, _ := k.store.noticesFor(kitBob); len(bobs) != 0 {
		t.Fatalf("the creator was told too: %q", bobs)
	}
}

// Without a known author the creator is told; without a creator, the room's owner.
func TestTripNoticeFallsBackToTheCreatorThenTheRoomOwner(t *testing.T) {
	k, src := noticeKit(t)
	k.store.addItem(noticeRoom, 10, "parrot", kitBob, src) // no author recorded
	k.join(noticeRoom, "alice")
	trip(k)
	if all, _ := k.store.noticesFor(kitBob); len(all) != 1 {
		t.Fatalf("the creator's notices = %q", all)
	}

	k2, src2 := noticeKit(t)
	k2.store.addItem(noticeRoom, 10, "parrot", 0, src2) // neither author nor creator
	k2.join(noticeRoom, "bob")
	k2.say(noticeRoom, "bob", "timeout")
	if all, _ := k2.store.noticesFor(kitAlice); len(all) != 1 {
		t.Fatalf("the room owner's notices = %q", all)
	}
}

// A room script's notice names the room and the command to turn it back on.
func TestTripNoticeForARoomScript(t *testing.T) {
	k, src := noticeKit(t)
	k.store.setRoomScript(noticeRoom, src, true)
	k.store.rooms[noticeRoom] = func() WorldRoom { r := k.store.rooms[noticeRoom]; r.ScriptAuthorID = kitBob; return r }()
	k.join(noticeRoom, "alice")
	trip(k)
	all, _ := k.store.noticesFor(kitBob)
	if len(all) != 1 || !hasNotice(all, "Your script on the room Workshop was switched off: ", "'script enable' in that room") {
		t.Fatalf("bob's notices = %q", all)
	}
}

// A connected author sees the notice at once, on every session they have, once
// per session, and it is marked read; an offline author's stays unread.
func TestNoticeIsDeliveredLiveToAConnectedAuthor(t *testing.T) {
	k, src := noticeKit(t)
	k.store.addItem(noticeRoom, 10, "parrot", kitBob, src)
	k.store.addRoom(2, "Lounge", kitAlice)
	k.join(noticeRoom, "alice")
	bobHere := k.join(noticeRoom, "bob") // in the room
	bobOther := k.join(2, "bob")         // a second session, elsewhere
	drain(bobHere.Events)
	drain(bobOther.Events)
	trip(k)

	for name, sub := range map[string]WorldSubscription{"in the room": bobHere, "elsewhere": bobOther} {
		var got []string
		for _, m := range drain(sub.Events) {
			if m.Kind == WorldEventEmote && strings.HasPrefix(m.Body, "* [notice] ") {
				got = append(got, m.Body)
			}
		}
		if len(got) != 1 || !strings.Contains(got[0], `Your script on "parrot"`) {
			t.Errorf("bob's session %s got %q, want exactly one notice line", name, got)
		}
	}
	if all, unread := k.store.noticesFor(kitBob); len(all) != 1 || len(unread) != 0 {
		t.Fatalf("delivered notice: %d stored, %d unread; want 1 and 0", len(all), len(unread))
	}

	// Offline: it waits.
	k2, src2 := noticeKit(t)
	k2.store.addItem(noticeRoom, 10, "parrot", kitBob, src2)
	k2.join(noticeRoom, "alice")
	trip(k2)
	if all, unread := k2.store.noticesFor(kitBob); len(all) != 1 || len(unread) != 1 {
		t.Fatalf("offline notice: %d stored, %d unread; want 1 and 1", len(all), len(unread))
	}
	got, err := k2.sessionFor(kitBob).TakeScriptNotices(t.Context())
	if err != nil || len(got) != 1 {
		t.Fatalf("TakeScriptNotices = %v, %v", got, err)
	}
	if got, _ := k2.sessionFor(kitBob).TakeScriptNotices(t.Context()); len(got) != 0 {
		t.Fatalf("a notice was shown twice: %v", got)
	}
}

// One session in two rooms (impossible through the TUI, but the hub allows it) is
// still told once.
func TestNotifyUserDeduplicatesBySession(t *testing.T) {
	hub := NewWorldHub()
	a := hub.Join(t.Context(), 1, 77, 5, "eve")
	b := hub.Join(t.Context(), 2, 77, 5, "eve")
	other := hub.Join(t.Context(), 1, 78, 6, "frank")
	defer a.Cancel()
	defer b.Cancel()
	defer other.Cancel()
	drain(a.Events)
	drain(b.Events)
	drain(other.Events)
	if !hub.NotifyUser(5, "hello") {
		t.Fatal("NotifyUser reported nobody connected")
	}
	if n := len(drain(a.Events)) + len(drain(b.Events)); n != 1 {
		t.Fatalf("one session got %d lines, want 1", n)
	}
	if n := len(drain(other.Events)); n != 0 {
		t.Fatalf("another member got %d lines", n)
	}
	if hub.NotifyUser(99, "nobody") {
		t.Fatal("NotifyUser reported delivery to a member who is not connected")
	}
}

// If the author saved a newer version while the old one was failing, the
// conditional disable switches nothing off, so nobody is told it was.
func TestNoNoticeWhenANewerVersionWasSaved(t *testing.T) {
	k, src := noticeKit(t)
	k.store.addItem(noticeRoom, 10, "parrot", kitBob, src)
	k.join(noticeRoom, "alice")
	k.store.setItemSource(10, k.script(&fakeScript{}), true) // saved, not yet reloaded
	trip(k)
	if all, _ := k.store.noticesFor(kitBob); len(all) != 0 {
		t.Fatalf("a notice was created for a script that is still enabled: %q", all)
	}
}
