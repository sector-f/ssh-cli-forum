package service

import (
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/script"
)

// Tick scheduling. The runtime checks for due ticks every TickCheck (1s by
// default); a script's `tick = N` means every N*TickUnit (1s), never less than
// MinTick (10s).

const tickRoom = 1

func tickKit(t *testing.T, tickSeconds int, tweak ...func(*WorldScriptConfig)) (*kit, string) {
	t.Helper()
	k := newKit(t, tweak...)
	k.store.addRoom(tickRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{tick: tickSeconds})
	k.store.addItem(tickRoom, 10, "clock", kitBob, src)
	return k, src
}

func TestTickIntervalIsFlooredAtMinTick(t *testing.T) {
	k, src := tickKit(t, 1) // asks for every second
	k.join(tickRoom, "alice")
	eng := k.engineOf(src)
	k.advance(9 * time.Second)
	if got := eng.count("tick"); got != 0 {
		t.Fatalf("ticked %d times within the 10s floor", got)
	}
	k.advance(time.Second)
	if got := eng.count("tick"); got != 1 {
		t.Fatalf("ticked %d times at 10s, want 1", got)
	}
	k.advance(35 * time.Second)
	if got := eng.count("tick"); got != 4 {
		t.Fatalf("ticked %d times by 45s, want 4 (10s, 20s, 30s, 40s)", got)
	}
}

func TestTickIntervalAboveTheFloorIsHonoured(t *testing.T) {
	k, src := tickKit(t, 25)
	k.join(tickRoom, "alice")
	eng := k.engineOf(src)
	k.advance(24 * time.Second)
	if eng.count("tick") != 0 {
		t.Fatal("ticked early")
	}
	k.advance(time.Second)
	k.advance(25 * time.Second)
	if got := eng.count("tick"); got != 2 {
		t.Fatalf("ticked %d times by 50s, want 2", got)
	}
	// The tick event carries the clock's time.
	if got, want := eng.events[len(eng.events)-1].Now, k.clock.Now().Unix(); got != want {
		t.Fatalf("tick Now = %d, want %d", got, want)
	}
}

func TestTickUnitScalesTheDeclaredInterval(t *testing.T) {
	k, src := tickKit(t, 3, func(c *WorldScriptConfig) { c.TickUnit = time.Minute })
	k.join(tickRoom, "alice")
	eng := k.engineOf(src)
	k.advance(179 * time.Second)
	if eng.count("tick") != 0 {
		t.Fatal("ticked before 3 units")
	}
	k.advance(time.Second)
	if eng.count("tick") != 1 {
		t.Fatal("did not tick at 3 units")
	}
}

func TestScriptsWithoutATickDeclarationNeverTick(t *testing.T) {
	k, src := tickKit(t, 0)
	k.join(tickRoom, "alice")
	k.advance(time.Hour)
	if got := k.engineOf(src).count("tick"); got != 0 {
		t.Fatalf("a script with no tick got %d ticks", got)
	}
}

func TestIdleRoomsDoNotTickAndResumeFromTheReactivation(t *testing.T) {
	k, src := tickKit(t, 10)
	alice := k.join(tickRoom, "alice")
	first := k.engineOf(src)
	k.advance(10 * time.Second)
	if first.count("tick") != 1 {
		t.Fatal("no tick while occupied")
	}
	k.leave(alice)
	k.advance(time.Hour)
	if first.count("tick") != 1 || first.closes != 1 {
		t.Fatalf("idle room: %d ticks, closed %d times; want 1 tick and a closed engine", first.count("tick"), first.closes)
	}
	k.join(tickRoom, "alice")
	second := k.engineOf(src)
	if second == first {
		t.Fatal("reactivation reused the closed engine")
	}
	k.advance(9 * time.Second)
	if second.count("tick") != 0 {
		t.Fatal("the new activation ticked before one interval passed (stale schedule?)")
	}
	k.advance(time.Second)
	if second.count("tick") != 1 {
		t.Fatal("the new activation never ticked")
	}
}

// Ticks that cannot run (the owner is out of budget) are dropped, not queued up:
// when the budget comes back the script gets one tick per interval, not a burst.
func TestDroppedTicksAreRescheduledNotQueued(t *testing.T) {
	k := newKit(t)
	k.store.addRoom(tickRoom, "Workshop", kitAlice)
	spec := k.slow(2*time.Second, "say") // one say: 500 - 2000 = -1500ms of debt
	spec.tick = 10
	src := k.script(spec)
	k.store.addItem(tickRoom, 10, "clock", kitBob, src)
	k.join(tickRoom, "alice")
	eng := k.engineOf(src)
	k.say(tickRoom, "alice", "go")
	// The debt takes 30s to repay (50ms/s); ticks are due at 10s, 20s and 30s.
	k.advance(30 * time.Second)
	if got := eng.count("tick"); got != 0 {
		t.Fatalf("%d ticks ran while the owner was overspent", got)
	}
	if n := strings.Count(k.logOf(WorldOwnerItem, 10), "owner CPU budget exhausted"); n != 1 {
		t.Fatalf("log notes starvation %d times, want once", n)
	}
	// The next boundary (40s) is the first with budget: exactly one tick, with no backlog.
	k.advance(10 * time.Second)
	if got := eng.count("tick"); got != 1 {
		t.Fatalf("%d ticks ran when the budget returned, want 1", got)
	}
	k.advance(10 * time.Second)
	if got := eng.count("tick"); got != 2 {
		t.Fatalf("%d ticks after the next interval, want 2", got)
	}
}

func TestTrippedObjectsStopTicking(t *testing.T) {
	k := newKit(t, func(c *WorldScriptConfig) { c.MaxConsecutiveTimeouts = 2 })
	k.store.addRoom(tickRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{tick: 10, run: func(ev script.Event, _ script.Emitter) error {
		if ev.Kind == "tick" {
			return timeoutErr()
		}
		return nil
	}})
	k.store.addItem(tickRoom, 10, "clock", kitBob, src)
	k.join(tickRoom, "alice")
	eng := k.engineOf(src)
	k.advance(time.Minute)
	if got := eng.count("tick"); got != 2 {
		t.Fatalf("ticked %d times, want 2 (the limit) and then never again", got)
	}
	if !tripped(k, 10) || eng.closes != 1 || k.objects(tickRoom) != 0 {
		t.Fatalf("after the trip: enabled=%v closes=%d objects=%d", !tripped(k, 10), eng.closes, k.objects(tickRoom))
	}
}

// One tick pass visits every room; a tripped object in one room does not stop the others.
func TestTicksReachEveryActiveRoom(t *testing.T) {
	k := newKit(t)
	k.store.addRoom(1, "One", kitAlice)
	k.store.addRoom(2, "Two", kitAlice)
	src := k.script(&fakeScript{tick: 10})
	k.store.addItem(1, 10, "a", kitBob, src)
	k.store.addItem(2, 11, "b", kitBob, src)
	k.join(1, "alice")
	k.join(2, "carol")
	k.advance(10 * time.Second)
	for _, e := range k.enginesOf(src) {
		if e.count("tick") != 1 {
			t.Fatalf("an engine got %d ticks, want 1", e.count("tick"))
		}
	}
}
