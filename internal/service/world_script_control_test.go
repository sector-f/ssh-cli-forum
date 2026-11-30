package service

import (
	"context"
	"testing"
	"time"
)

// The server-wide control record: an on/off switch and an epoch that reaches the
// running runtime through its poll (once per tick), so that forumctl and in-app
// admin actions take effect live.

const (
	ctlRoom  = 1
	ctlRoom2 = 2
)

// controlKit has two rooms, each with one ticking item that counts its events.
func controlKit(t *testing.T) (*kit, string, string) {
	t.Helper()
	k := newKit(t, func(c *WorldScriptConfig) { c.MinTick = time.Second })
	k.store.addRoom(ctlRoom, "Workshop", kitAlice)
	k.store.addRoom(ctlRoom2, "Lounge", kitAlice)
	a := k.script(&fakeScript{tick: 1, verbs: []string{"poke"}})
	b := k.script(&fakeScript{tick: 1})
	k.store.addItem(ctlRoom, 10, "clock", kitBob, a)
	k.store.addItem(ctlRoom2, 20, "lamp", kitBob, b)
	return k, a, b
}

func eventCount(k *kit, src string) int {
	n := 0
	for _, e := range k.enginesOf(src) {
		n += len(e.events)
	}
	return n
}

func TestTurningScriptingOffClosesEveryRoomAndStopsEverything(t *testing.T) {
	k, a, b := controlKit(t)
	k.join(ctlRoom, "alice")
	k.join(ctlRoom2, "carol")
	k.advance(2 * time.Second)
	if eventCount(k, a) == 0 || eventCount(k, b) == 0 {
		t.Fatal("setup: the scripts did not run")
	}

	k.store.setControl(false, 0)
	k.advance(time.Second) // the next poll sees it
	for _, src := range []string{a, b} {
		if es := k.enginesOf(src); len(es) != 1 || es[0].closes != 1 {
			t.Fatalf("%s: engines %d, the first closed %d times; want one engine, closed", src, len(es), es[0].closes)
		}
	}
	if k.objects(ctlRoom) != 0 || k.objects(ctlRoom2) != 0 {
		t.Fatal("scripts are still loaded")
	}
	if !k.rt.scriptingOff() {
		t.Fatal("the cached off state was not set")
	}

	// Nothing ticks, hears or is built any more, even for a brand-new occupant.
	before := eventCount(k, a) + eventCount(k, b)
	built := len(k.engines)
	k.say(ctlRoom, "alice", "anyone?")
	k.advance(time.Minute)
	k.join(ctlRoom2, "bob") // an enter event in an occupied room
	if got := eventCount(k, a) + eventCount(k, b); got != before {
		t.Fatalf("scripts handled %d events while scripting was off", got-before)
	}
	if len(k.engines) != built {
		t.Fatalf("%d engines were built while scripting was off", len(k.engines)-built)
	}
	// A room that wakes up while off loads nothing.
	k.store.addRoom(3, "Cellar", kitAlice)
	k.store.addItem(3, 30, "bat", kitBob, k.script(&fakeScript{}))
	k.join(3, "bob")
	if len(k.engines) != built || k.objects(3) != 0 {
		t.Fatal("a room activated while off loaded its scripts")
	}
}

func TestTurningScriptingOnRestoresOccupiedRoomsOnly(t *testing.T) {
	k, a, b := controlKit(t)
	k.join(ctlRoom, "alice")
	lounge := k.join(ctlRoom2, "carol")
	k.store.setControl(false, 0)
	k.advance(time.Second)
	k.leave(lounge) // the lounge empties while scripting is off

	k.store.setControl(true, 0)
	k.advance(time.Second)
	if es := k.enginesOf(a); len(es) != 2 || es[1].closes != 0 || k.objects(ctlRoom) != 1 {
		t.Fatalf("the occupied room was not restored: %d engines, %d objects", len(es), k.objects(ctlRoom))
	}
	if len(k.enginesOf(b)) != 1 || k.objects(ctlRoom2) != 0 {
		t.Fatalf("an empty room was loaded: %d engines for its script", len(k.enginesOf(b)))
	}
	if k.rt.scriptingOff() {
		t.Fatal("still cached as off")
	}
	// And it is live: the restored script ticks again.
	n := eventCount(k, a)
	k.advance(2 * time.Second)
	if eventCount(k, a) == n {
		t.Fatal("the restored script does not tick")
	}
}

// Changing the control epoch is how any out-of-process change reaches the running
// server: every loaded room is rebuilt from the database, with no in-process call.
func TestAnEpochBumpReloadsLoadedRooms(t *testing.T) {
	k, a, _ := controlKit(t)
	k.join(ctlRoom, "alice")
	k.advance(time.Second) // the first poll records the epoch
	replacement := k.script(&fakeScript{verbs: []string{"new"}})
	k.store.setItemSource(10, replacement, true) // changed behind the runtime's back

	k.advance(2 * time.Second) // no epoch change: nothing is reloaded
	if len(k.enginesOf(replacement)) != 0 {
		t.Fatal("the room reloaded without an epoch change")
	}

	k.store.setControl(true, 1)
	k.advance(time.Second)
	if es := k.enginesOf(replacement); len(es) != 1 || es[0].closes != 0 {
		t.Fatalf("the new source was not loaded after the epoch bump: %d engines", len(es))
	}
	if old := k.enginesOf(a); old[len(old)-1].closes != 1 {
		t.Fatal("the old engine was not closed")
	}
	// The same epoch again is not a change.
	built := len(k.engines)
	k.advance(5 * time.Second)
	if len(k.engines) != built {
		t.Fatal("rooms reloaded again with the epoch unchanged")
	}
}

// A script disabled behind the server's back stops once the epoch moves.
func TestAnEpochBumpStopsAScriptDisabledElsewhere(t *testing.T) {
	k, a, _ := controlKit(t)
	k.join(ctlRoom, "alice")
	k.advance(time.Second)
	k.store.item(10).ScriptEnabled = false
	k.store.setControl(true, 7)
	k.advance(time.Second)
	if k.objects(ctlRoom) != 0 {
		t.Fatal("the disabled script is still loaded")
	}
	if es := k.enginesOf(a); es[0].closes != 1 {
		t.Fatal("its engine was not closed")
	}
}

func TestRefreshAppliesAtOnceWithoutATick(t *testing.T) {
	k, a, _ := controlKit(t)
	k.join(ctlRoom, "alice")
	k.store.setControl(false, 0)
	k.rt.Refresh()
	k.pump() // no clock movement, no tick
	if es := k.enginesOf(a); es[0].closes != 1 || !k.rt.scriptingOff() {
		t.Fatal("Refresh did not apply the switch")
	}
	k.store.setControl(true, 0)
	k.rt.Refresh()
	k.pump()
	if k.objects(ctlRoom) != 1 || k.rt.scriptingOff() {
		t.Fatal("Refresh did not apply turning it back on")
	}
}

func TestThePollCostsOneStoreCallPerTick(t *testing.T) {
	k, _, _ := controlKit(t)
	k.join(ctlRoom, "alice")
	base := k.store.controlReads
	k.advance(5 * time.Second) // TickCheck is 1s: five ticks
	if got := k.store.controlReads - base; got != 5 {
		t.Fatalf("%d control reads for 5 ticks, want exactly 5", got)
	}
	// Idle servers poll too: it is what notices a switch being turned on.
	k.advance(3 * time.Second)
	if got := k.store.controlReads - base; got != 8 {
		t.Fatalf("%d control reads for 8 ticks, want exactly 8", got)
	}
}

// A server that starts with scripting off never loads a script, even before its
// first tick.
func TestStartingWithScriptingOffLoadsNothing(t *testing.T) {
	k, a, _ := controlKit(t)
	k.store.setControl(false, 0)
	k.rt.pollControl() // what run() does first
	k.join(ctlRoom, "alice")
	if len(k.enginesOf(a)) != 0 || !k.active(ctlRoom) {
		t.Fatalf("started off: %d engines, active=%v", len(k.enginesOf(a)), k.active(ctlRoom))
	}
	k.store.setControl(true, 0)
	k.advance(time.Second)
	if len(k.enginesOf(a)) != 1 {
		t.Fatal("turning it on did not load the occupied room")
	}
}

// While off, the session methods say so without a database call or the run loop.
func TestSessionMethodsRefuseWhileScriptingIsOff(t *testing.T) {
	k, a, _ := controlKit(t)
	k.store.item(10).Verbs = []string{"poke"}
	bob, _ := k.joinSession(ctlRoom, kitBob)
	k.store.setControl(false, 0)
	k.advance(time.Second)
	reads := k.store.controlReads
	ctx := context.Background()

	if err := bob.SetItemScript(ctx, ctlRoom, "clock", a, true); err != ErrScriptingDisabled {
		t.Fatalf("enabling while off = %v, want ErrScriptingDisabled", err)
	}
	if err := bob.SetRoomScript(ctx, ctlRoom, "x = 1", true); err != ErrScriptingDisabled {
		t.Fatalf("enabling a room script while off = %v, want ErrScriptingDisabled", err)
	}
	if err := bob.UseItem(ctx, ctlRoom, "clock", "poke", nil); err != ErrScriptingDisabled {
		t.Fatalf("UseItem while off = %v, want ErrScriptingDisabled", err)
	}
	if k.store.controlReads != reads {
		t.Fatal("refusing needed a control read")
	}
	// Switching a script off is still allowed. While scripting is off, nothing runs,
	// so no verbs are on offer.
	if err := bob.SetItemScript(ctx, ctlRoom, "clock", a, false); err != nil {
		t.Fatalf("disabling while off = %v", err)
	}
	k.store.item(10).ScriptEnabled = true
	k.store.item(10).Verbs = []string{"poke"} // as the author's last enabled save recorded
	if verbs, err := bob.ItemVerbs(ctx, ctlRoom, "clock"); err != nil || len(verbs) != 0 {
		t.Fatalf("ItemVerbs while off = %v, %v; want none", verbs, err)
	}

	k.store.setControl(true, 0)
	k.advance(time.Second)
	if verbs, err := bob.ItemVerbs(ctx, ctlRoom, "clock"); err != nil || len(verbs) != 1 {
		t.Fatalf("ItemVerbs after turning it on = %v, %v", verbs, err)
	}
	if err := bob.UseItem(ctx, ctlRoom, "clock", "poke", nil); err != nil {
		t.Fatalf("UseItem after turning it on = %v", err)
	}
}
