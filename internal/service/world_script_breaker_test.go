package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/script"
)

// The circuit breaker, with scripted handler results instead of real timeouts.

// byText is a handler whose result depends on what was said: "timeout" and "error"
// fail the way the engine would, "memory" and "state" violate memory limits, and
// anything else succeeds.
func byText(ev script.Event, _ script.Emitter) error {
	switch ev.Text {
	case "timeout":
		return timeoutErr()
	case "error":
		return errPlain
	case "memory":
		return fmt.Errorf("handler: %w", script.ErrMemoryBudget)
	case "state":
		return fmt.Errorf("handler: %w", script.ErrStateTooLarge)
	case "both":
		return fmt.Errorf("%w; %w", timeoutErr(), script.ErrStateTooLarge)
	}
	return nil
}

const breakerRoom = 1

// breakerKit has one item (id 10, bob's) running byText with the given limit.
func breakerKit(t *testing.T, limit int) (*kit, string, *fakeEngine) {
	t.Helper()
	k := newKit(t, func(c *WorldScriptConfig) { c.MaxConsecutiveTimeouts = limit })
	k.store.addRoom(breakerRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{run: byText, verbs: []string{"poke"}})
	k.store.addItem(breakerRoom, 10, "spinner", kitBob, src)
	k.join(breakerRoom, "alice")
	return k, src, k.engineOf(src)
}

func (k *kit) sayAll(texts ...string) {
	for _, text := range texts {
		k.say(breakerRoom, "alice", text)
	}
}

func tripped(k *kit, id int) bool { return !k.store.item(id).ScriptEnabled }

func TestConsecutiveTimeoutsTripAtExactlyTheLimit(t *testing.T) {
	k, src, eng := breakerKit(t, 3)
	k.sayAll("timeout", "timeout")
	if tripped(k, 10) || k.objects(breakerRoom) != 1 {
		t.Fatalf("tripped after only 2 timeouts:\n%s", k.logOf(WorldOwnerItem, 10))
	}
	k.sayAll("timeout")
	if !tripped(k, 10) {
		t.Fatalf("not tripped after 3 timeouts:\n%s", k.logOf(WorldOwnerItem, 10))
	}
	if k.store.item(10).Script != src {
		t.Fatal("tripping changed the stored source")
	}
	if !strings.Contains(k.logOf(WorldOwnerItem, 10), "disabled automatically after 3 consecutive timeouts") {
		t.Fatalf("log does not explain the shutdown:\n%s", k.logOf(WorldOwnerItem, 10))
	}
	if eng.closes != 1 {
		t.Fatalf("engine closed %d times, want once", eng.closes)
	}
	if k.objects(breakerRoom) != 0 {
		t.Fatal("the tripped object was not pruned from the room")
	}
	// The object receives no further events.
	k.sayAll("ok", "ok", "timeout")
	if got := eng.count("say"); got != 3 {
		t.Fatalf("handler ran %d times, want 3 (nothing after the trip)", got)
	}
	if len(k.store.disables) != 1 {
		t.Fatalf("store saw %d disables, want 1: %v", len(k.store.disables), k.store.disables)
	}
}

func TestPlainErrorsBetweenTimeoutsNeitherResetNorAdvance(t *testing.T) {
	k, _, _ := breakerKit(t, 3)
	k.sayAll("timeout", "error", "timeout", "error", "error")
	if tripped(k, 10) {
		t.Fatalf("plain errors advanced the count:\n%s", k.logOf(WorldOwnerItem, 10))
	}
	k.sayAll("timeout") // the third timeout: the errors in between did not reset it
	if !tripped(k, 10) {
		t.Fatal("plain errors reset the timeout count")
	}
}

func TestSuccessBetweenTimeoutsResetsTheCount(t *testing.T) {
	k, _, _ := breakerKit(t, 3)
	k.sayAll("timeout", "timeout", "ok", "timeout", "timeout")
	if tripped(k, 10) {
		t.Fatalf("a success did not reset the count:\n%s", k.logOf(WorldOwnerItem, 10))
	}
	k.sayAll("timeout")
	if !tripped(k, 10) {
		t.Fatal("three timeouts since the last success did not trip")
	}
}

func TestPlainErrorsNeverTripAndAreAllLogged(t *testing.T) {
	k, _, eng := breakerKit(t, 2)
	for i := 0; i < 25; i++ {
		k.sayAll("error")
	}
	if tripped(k, 10) || strings.Contains(k.logOf(WorldOwnerItem, 10), "disabled automatically") {
		t.Fatalf("plain errors disabled the script:\n%s", k.logOf(WorldOwnerItem, 10))
	}
	if got := eng.count("say"); got != 25 {
		t.Fatalf("handler ran %d times, want 25", got)
	}
	if n := strings.Count(k.logOf(WorldOwnerItem, 10), "say handler failed"); n != 25 {
		t.Fatalf("log shows %d failures, want every one of 25", n)
	}
}

// Bad input from another member (a verb argument) must not switch an honest
// script off: the invoker is told it failed but the breaker stays quiet.
func TestFailingVerbsNeverTripAndTellTheInvokerTheyFailed(t *testing.T) {
	k := newKit(t, func(c *WorldScriptConfig) { c.MaxConsecutiveTimeouts = 2 })
	k.store.addRoom(breakerRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{verbs: []string{"boom"}, run: func(ev script.Event, _ script.Emitter) error {
		if ev.Kind == "verb" {
			return errPlain
		}
		return nil
	}})
	k.store.addItem(breakerRoom, 10, "calc", kitBob, src)
	carol := k.join(breakerRoom, "carol")
	for i := 0; i < 10; i++ {
		if err := k.use(breakerRoom, 10, "carol", "boom"); err != nil {
			t.Fatalf("UseItem = %v, want nil: it only queues", err)
		}
		if got := systemLines(carol); !eq(got, "* calc did not respond (its script failed).") {
			t.Fatalf("carol was told %q after a failing verb", got)
		}
	}
	if tripped(k, 10) {
		t.Fatalf("failing verbs disabled the script:\n%s", k.logOf(WorldOwnerItem, 10))
	}
	if n := strings.Count(k.logOf(WorldOwnerItem, 10), "verb handler failed"); n != 10 {
		t.Fatalf("log shows %d failures, want 10", n)
	}
}

func TestMemoryViolationsTripImmediately(t *testing.T) {
	for _, text := range []string{"memory", "state", "both"} {
		t.Run(text, func(t *testing.T) {
			k, _, eng := breakerKit(t, 100)
			k.sayAll(text)
			if !tripped(k, 10) {
				t.Fatalf("a %q violation did not trip at once", text)
			}
			if !strings.Contains(k.logOf(WorldOwnerItem, 10), "exceeded memory limits") {
				t.Fatalf("log:\n%s", k.logOf(WorldOwnerItem, 10))
			}
			if eng.closes != 1 {
				t.Fatalf("engine closed %d times", eng.closes)
			}
		})
	}
}

func TestTrippedScriptHasNoVerbsAndRefusesUse(t *testing.T) {
	k, _, _ := breakerKit(t, 1)
	k.sayAll("timeout")
	// The member's own command is refused at once: the stored flag says it is off.
	bob, sub := k.joinSession(breakerRoom, kitCarol)
	if err := bob.UseItem(context.Background(), breakerRoom, "spinner", "poke", nil); err != ErrItemNotScripted {
		t.Fatalf("UseItem on a tripped script = %v, want ErrItemNotScripted", err)
	}
	// A request that was queued before the trip reaches the loop and is told so.
	stale := *k.store.item(10)
	if err := k.rt.UseItem(breakerRoom, stale, "carol", "poke", nil); err != nil {
		t.Fatal(err)
	}
	k.pump()
	if got := systemLines(sub); !eq(got, "* spinner no longer responds to commands.") {
		t.Fatalf("carol was told %q", got)
	}
	verbs, err := bob.ItemVerbs(context.Background(), breakerRoom, "spinner")
	if err != nil || len(verbs) != 0 {
		t.Fatalf("ItemVerbs on a tripped script = %v, %v; want none", verbs, err)
	}
}

// A verb that times out counts like any other timeout and the caller is told it failed.
func TestVerbTimeoutsCountTowardTheBreaker(t *testing.T) {
	k := newKit(t, func(c *WorldScriptConfig) { c.MaxConsecutiveTimeouts = 2 })
	k.store.addRoom(breakerRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{verbs: []string{"spin"}, run: func(ev script.Event, _ script.Emitter) error {
		if ev.Kind == "verb" {
			return timeoutErr()
		}
		return nil
	}})
	k.store.addItem(breakerRoom, 10, "spinner", kitBob, src)
	alice := k.join(breakerRoom, "alice")
	for i := 0; i < 2; i++ {
		if err := k.use(breakerRoom, 10, "alice", "spin"); err != nil {
			t.Fatalf("spin = %v, want nil", err)
		}
		if got := systemLines(alice); !eq(got, "* spinner did not respond (its script failed).") {
			t.Fatalf("alice was told %q", got)
		}
	}
	if !tripped(k, 10) {
		t.Fatal("two verb timeouts did not trip a limit of 2")
	}
}

// The trip is written to the database, and a room that is rebuilt from it does
// not bring the script back.
func TestTripPersistsAndSurvivesReloadAndReactivation(t *testing.T) {
	k, src, _ := breakerKit(t, 1)
	k.sayAll("timeout")
	if !tripped(k, 10) {
		t.Fatal("not tripped")
	}
	built := len(k.enginesOf(src))

	k.rt.Reload(breakerRoom)
	k.pump()
	if got := len(k.enginesOf(src)); got != built || k.objects(breakerRoom) != 0 {
		t.Fatalf("a reload rebuilt the disabled script (%d engines, %d objects)", got, k.objects(breakerRoom))
	}
	// Everyone leaves and a member comes back: the room is rebuilt from the store.
	k.rt.deactivate(breakerRoom)
	k.rt.activate(breakerRoom)
	if got := len(k.enginesOf(src)); got != built || k.objects(breakerRoom) != 0 {
		t.Fatalf("reactivation brought the disabled script back (%d engines)", got)
	}
	// Saving the (same) source again re-enables it with a fresh failure count.
	k.store.setItemSource(10, src, true)
	k.rt.Reload(breakerRoom)
	k.pump()
	if k.objects(breakerRoom) != 1 {
		t.Fatal("a re-enabled script was not loaded")
	}
	k.sayAll("ok")
	if got := k.engineOf(src).count("say"); got != 1 {
		t.Fatalf("re-enabled script ran %d times, want 1", got)
	}
}

func TestRoomScriptTripPersists(t *testing.T) {
	k := newKit(t, func(c *WorldScriptConfig) { c.MaxConsecutiveTimeouts = 1 })
	k.store.addRoom(breakerRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{run: byText})
	k.store.setRoomScript(breakerRoom, src, true)
	k.join(breakerRoom, "alice")
	k.sayAll("timeout")
	room := k.store.rooms[breakerRoom]
	if room.ScriptEnabled || room.Script != src {
		t.Fatalf("room after the breaker = enabled %v, source kept %v; want disabled, source kept", room.ScriptEnabled, room.Script == src)
	}
	if len(k.store.disables) != 1 || k.store.disables[0] != "room 1" {
		t.Fatalf("store disables = %v, want [room 1]", k.store.disables)
	}
	if !strings.Contains(k.logOf(WorldOwnerRoom, breakerRoom), "disabled automatically") {
		t.Fatalf("room log:\n%s", k.logOf(WorldOwnerRoom, breakerRoom))
	}
}

// If the author saved a corrected script at nearly the moment the old one trips,
// the trip must not switch the new version off: the store only disables the
// version that failed. The race is made deterministic by changing the store
// behind the runtime's back, so the old object keeps running.
func TestTripDoesNotDisableANewerSavedVersion(t *testing.T) {
	k, _, _ := breakerKit(t, 2)
	k.sayAll("ok")
	const fixed = "a newer version the runtime has not loaded yet"
	k.store.setItemSource(10, fixed, true)
	k.sayAll("timeout", "timeout")
	if !strings.Contains(k.logOf(WorldOwnerItem, 10), "disabled automatically after 2 consecutive timeouts") {
		t.Fatalf("the old version did not trip:\n%s", k.logOf(WorldOwnerItem, 10))
	}
	if it := k.store.item(10); !it.ScriptEnabled || it.Script != fixed {
		t.Fatalf("after the old version tripped: enabled=%v source kept=%v; want the new version still enabled", it.ScriptEnabled, it.Script == fixed)
	}
	if len(k.store.disables) != 1 {
		t.Fatalf("the store was asked %d times, want once", len(k.store.disables))
	}
}

func TestTripReportsWhenTheDatabaseWriteFails(t *testing.T) {
	k, _, eng := breakerKit(t, 1)
	k.store.disableErr = errors.New("disk full")
	k.sayAll("timeout")
	if !strings.Contains(k.logOf(WorldOwnerItem, 10), "could not record this: disk full") {
		t.Fatalf("log:\n%s", k.logOf(WorldOwnerItem, 10))
	}
	if eng.closes != 1 || k.objects(breakerRoom) != 0 {
		t.Fatal("a failed database write must still stop the script for this activation")
	}
}

// Events dropped for lack of budget never reached a handler, so they are not
// failures: they must neither count as timeouts nor reset the count.
func TestDroppedEventsNeverCountAgainstTheBreaker(t *testing.T) {
	k := newKit(t, func(c *WorldScriptConfig) { c.MaxConsecutiveTimeouts = 3 })
	k.store.addRoom(breakerRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{run: func(ev script.Event, _ script.Emitter) error {
		if ev.Kind != "say" {
			return nil
		}
		k.clock.Elapse(300 * time.Millisecond)
		return timeoutErr()
	}})
	k.store.addItem(breakerRoom, 10, "spinner", kitBob, src)
	k.join(breakerRoom, "alice")
	eng := k.engineOf(src)
	// Two timeouts of 300ms exhaust the 500ms burst; the next 20 events are dropped.
	k.sayAll("a", "b")
	for i := 0; i < 20; i++ {
		k.sayAll("dropped")
	}
	if got := eng.count("say"); got != 2 {
		t.Fatalf("handler ran %d times, want 2", got)
	}
	if tripped(k, 10) {
		t.Fatal("dropped events counted as timeouts")
	}
	// The count of 2 is intact: one more real timeout, once the budget is back, trips it.
	k.advance(30 * time.Second)
	k.sayAll("c")
	if !tripped(k, 10) {
		t.Fatalf("the third real timeout did not trip (dropped events reset the count?):\n%s", k.logOf(WorldOwnerItem, 10))
	}
}

// Two failing objects in one event: tripping one must not disturb the other, and
// the room's list is rebuilt rather than compacted in place.
func TestTrippingOneObjectLeavesTheOthersRunning(t *testing.T) {
	k := newKit(t, func(c *WorldScriptConfig) { c.MaxConsecutiveTimeouts = 1 })
	k.store.addRoom(breakerRoom, "Workshop", kitAlice)
	bad := k.script(&fakeScript{run: byText})
	good := k.script(&fakeScript{})
	k.store.addItem(breakerRoom, 10, "bad", kitBob, bad)
	k.store.addItem(breakerRoom, 11, "good", kitCarol, good)
	k.store.addItem(breakerRoom, 12, "bad2", kitBob, bad)
	k.join(breakerRoom, "alice")
	k.sayAll("timeout", "hello")
	if !tripped(k, 10) || !tripped(k, 12) || tripped(k, 11) {
		t.Fatalf("enabled flags: bad=%v good=%v bad2=%v", !tripped(k, 10), !tripped(k, 11), !tripped(k, 12))
	}
	if got := k.engineOf(good).count("say"); got != 2 {
		t.Fatalf("the healthy script saw %d events, want 2", got)
	}
	if k.objects(breakerRoom) != 1 {
		t.Fatalf("%d objects left, want only the healthy one", k.objects(breakerRoom))
	}
}

// The reason a script was switched off is stored with it, so its author can read
// it later (and after a restart), not only in the in-memory log.
func TestTripPersistsItsReason(t *testing.T) {
	k, _, _ := breakerKit(t, 2)
	k.sayAll("timeout", "timeout")
	item := k.store.item(10)
	if item.ScriptEnabled {
		t.Fatal("script is still enabled")
	}
	if want := "disabled automatically after 2 consecutive timeouts"; !strings.Contains(item.ScriptDisabledReason, want) {
		t.Fatalf("stored reason = %q, want it to contain %q", item.ScriptDisabledReason, want)
	}

	// A room script's reason is stored the same way.
	k2 := newKit(t)
	k2.store.addRoom(breakerRoom, "Workshop", kitAlice)
	src := k2.script(&fakeScript{run: byText})
	k2.store.setRoomScript(breakerRoom, src, true)
	k2.join(breakerRoom, "alice")
	k2.say(breakerRoom, "alice", "memory")
	room := k2.store.rooms[breakerRoom]
	if room.ScriptEnabled || !strings.Contains(room.ScriptDisabledReason, "exceeded memory limits") {
		t.Fatalf("room after a memory violation: enabled=%v reason=%q", room.ScriptEnabled, room.ScriptDisabledReason)
	}
}
