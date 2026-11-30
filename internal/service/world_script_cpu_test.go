package service

import (
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/script"
)

// The owner CPU budget, on the fake clock. Defaults: 500ms burst (starting
// full), 50ms of credit per second. A handler's cost is the fake time it Elapses.

const cpuRoom = 1

func cpuKit(t *testing.T) *kit {
	t.Helper()
	k := newKit(t)
	k.store.addRoom(cpuRoom, "Workshop", kitAlice)
	return k
}

func TestOwnerBudgetDropsEventsOnceExhaustedThenRefills(t *testing.T) {
	k := cpuKit(t)
	src := k.script(k.slow(300*time.Millisecond, "say"))
	k.store.addItem(cpuRoom, 10, "burner", kitBob, src)
	k.join(cpuRoom, "alice")
	eng := k.engineOf(src)

	// 500ms burst: the first event leaves 200ms, the second overspends to -85ms
	// (50ms/s earned over the 300ms of the second event is credited first).
	for i := 0; i < 2; i++ {
		k.say(cpuRoom, "alice", "go")
	}
	if got := eng.count("say"); got != 2 {
		t.Fatalf("handler ran %d times, want 2 before the budget ran out", got)
	}
	// Everything after that is dropped, not queued, and says so once.
	for i := 0; i < 5; i++ {
		k.say(cpuRoom, "alice", "go")
	}
	if got := eng.count("say"); got != 2 {
		t.Fatalf("handler ran %d times, want events dropped while overspent", got)
	}
	log := k.logOf(WorldOwnerItem, 10)
	if n := strings.Count(log, "owner CPU budget exhausted"); n != 1 {
		t.Fatalf("log mentions the exhausted budget %d times, want once:\n%s", n, log)
	}
	if !k.store.item(10).ScriptEnabled || k.objects(cpuRoom) != 1 {
		t.Fatal("dropped events disabled or removed the script")
	}

	// The debt is 85ms at 50ms/s: still not positive after 1.7s, positive 1ms later.
	k.advance(1700 * time.Millisecond)
	k.say(cpuRoom, "alice", "go")
	if got := eng.count("say"); got != 2 {
		t.Fatalf("handler ran at 1.7s, exactly when the balance reaches zero (ran %d times)", got)
	}
	k.advance(time.Millisecond)
	k.say(cpuRoom, "alice", "go")
	if got := eng.count("say"); got != 3 {
		t.Fatalf("handler ran %d times after the budget refilled, want 3", got)
	}
	// The log notes starvation once per episode: running again re-arms it.
	for i := 0; i < 2; i++ {
		k.say(cpuRoom, "alice", "go")
	}
	if n := strings.Count(k.logOf(WorldOwnerItem, 10), "owner CPU budget exhausted"); n != 2 {
		t.Fatalf("a second episode logged %d notes in total, want 2", n)
	}
}

func TestOwnerBudgetsAreIsolatedBetweenOwners(t *testing.T) {
	k := cpuKit(t)
	burn := k.script(k.slow(time.Second, "say")) // overspends on the first event
	echo := k.script(&fakeScript{run: func(ev script.Event, out script.Emitter) error {
		if ev.Kind == "say" {
			out.Say("echo " + ev.Text)
		}
		return nil
	}})
	k.store.addItem(cpuRoom, 10, "burner", kitAlice, burn)
	k.store.addItem(cpuRoom, 11, "burner2", kitAlice, burn) // same owner: shares the budget
	k.store.addItem(cpuRoom, 12, "carols burner", kitCarol, burn)
	k.store.addItem(cpuRoom, 13, "echo", kitBob, echo)
	sub := k.join(cpuRoom, "carol")
	drain(sub.Events)

	for i := 1; i <= 5; i++ {
		k.say(cpuRoom, "carol", "line")
	}
	burners := k.enginesOf(burn) // ids 10, 11, 12 in load order
	if a, b, c := burners[0].count("say"), burners[1].count("say"), burners[2].count("say"); a != 1 || b != 0 || c != 1 {
		t.Fatalf("burner runs = %d, %d, %d; want 1, 0 (same owner, budget gone), 1 (a different owner)", a, b, c)
	}
	if got := k.engineOf(echo).count("say"); got != 5 {
		t.Fatalf("the echo of a third owner ran %d times, want all 5", got)
	}
	if lines := scriptLines(sub); len(lines) != 5 {
		t.Fatalf("the echo answered %d times, want 5: %q", len(lines), lines)
	}
	if strings.Contains(k.logOf(WorldOwnerItem, 13), "budget") {
		t.Fatal("a script within its owner's budget was throttled")
	}
}

// A debt outlives the objects that incurred it: emptying the room does not wipe
// it, and re-entering does not hand out a full budget.
func TestOverspentBudgetSurvivesTheRoomEmptyingAndRefillsWithTime(t *testing.T) {
	k := cpuKit(t)
	src := k.script(k.slow(1500*time.Millisecond, "say")) // 500 - 1500 = -1000ms
	k.store.addItem(cpuRoom, 10, "burner", kitBob, src)
	alice := k.join(cpuRoom, "alice")
	k.say(cpuRoom, "alice", "go")
	k.leave(alice)
	if k.active(cpuRoom) {
		t.Fatal("room stayed active after the last member left")
	}
	k.advance(time.Second) // a tick runs the owner sweep: the bucket is not full, so it is kept
	if _, ok := k.rt.owners[kitBob]; !ok {
		t.Fatal("an overspent owner's bucket was forgotten while the owner had nothing loaded")
	}

	k.join(cpuRoom, "alice")
	eng := k.engineOf(src) // a fresh engine from the reload
	k.say(cpuRoom, "alice", "go")
	if got := eng.count("say"); got != 0 {
		t.Fatalf("a handler ran %d times right after re-entering: the debt was wiped", got)
	}
	// The 1000ms debt incurred at the say is repaid 20s after it at 50ms/s; 1s of
	// that has passed. Zero is not enough: the balance must be positive.
	k.advance(18900 * time.Millisecond)
	k.advance(100 * time.Millisecond)
	k.say(cpuRoom, "alice", "go")
	if got := eng.count("say"); got != 0 {
		t.Fatalf("handler ran with the debt exactly repaid, not positive (%d runs)", got)
	}
	k.advance(time.Millisecond)
	k.say(cpuRoom, "alice", "go")
	if got := eng.count("say"); got != 1 {
		t.Fatalf("handler ran %d times after the debt was repaid, want 1", got)
	}
}

func TestOwnerBudgetMapIsBoundedByLoadedOwnersAndDebts(t *testing.T) {
	k := cpuKit(t)
	src := k.script(k.slow(700*time.Millisecond, "say")) // 500 - 700 = -200ms: a debt
	cheap := k.script(&fakeScript{})
	k.store.addItem(cpuRoom, 10, "burner", kitBob, src)
	k.store.addItem(cpuRoom, 11, "cheap", kitCarol, cheap)
	alice := k.join(cpuRoom, "alice")
	k.say(cpuRoom, "alice", "go")
	if len(k.rt.owners) != 2 {
		t.Fatalf("%d owner budgets while two owners have objects loaded, want 2", len(k.rt.owners))
	}
	k.advance(5 * time.Second)
	if len(k.rt.owners) != 2 {
		t.Fatal("budgets of owners with loaded objects were swept")
	}
	k.leave(alice) // nothing is loaded any more
	k.advance(time.Second)
	if _, ok := k.rt.owners[kitCarol]; ok {
		t.Fatal("a full bucket of an owner with nothing loaded was kept")
	}
	if _, ok := k.rt.owners[kitBob]; !ok {
		t.Fatal("an unrepaid debt was swept")
	}
	// Bob's balance is back to 100ms; 400ms more at 50ms/s fills the bucket.
	k.advance(10 * time.Second)
	if len(k.rt.owners) != 0 {
		t.Fatalf("owner budgets left after everything was repaid and unloaded: %d", len(k.rt.owners))
	}
}

func TestUseItemIsBusyWhileTheOwnerIsOverspentAndWorksAfterRefill(t *testing.T) {
	k := cpuKit(t)
	src := k.script(func() *fakeScript { f := k.slow(time.Second, "say"); f.verbs = []string{"poke"}; return f }())
	k.store.addItem(cpuRoom, 10, "gadget", kitBob, src)
	alice := k.join(cpuRoom, "alice")
	eng := k.engineOf(src)
	busy := "* gadget is busy right now; try again in a moment."

	k.say(cpuRoom, "alice", "heat up") // costs a full second: 500ms burst overspent
	if err := k.use(cpuRoom, 10, "alice", "poke"); err != nil {
		t.Fatalf("UseItem = %v: it only queues, the busy answer is a system line", err)
	}
	if got := systemLines(alice); !eq(got, busy) {
		t.Fatalf("alice was told %q while the owner is overspent, want %q", got, busy)
	}
	if got := eng.count("verb"); got != 0 {
		t.Fatalf("the verb ran %d times despite the busy error", got)
	}
	if n := strings.Count(k.logOf(WorldOwnerItem, 10), "owner CPU budget exhausted"); n != 1 {
		t.Fatalf("log notes the exhausted budget %d times, want once", n)
	}
	// 500ms of debt takes 10s to repay.
	k.advance(10 * time.Second)
	k.use(cpuRoom, 10, "alice", "poke")
	if got := systemLines(alice); !eq(got, busy) {
		t.Fatalf("alice was told %q when the balance is exactly zero, want still busy", got)
	}
	k.advance(time.Millisecond)
	k.use(cpuRoom, 10, "alice", "poke")
	if got := systemLines(alice); len(got) != 0 {
		t.Fatalf("alice was told %q after the refill", got)
	}
	if got := eng.count("verb"); got != 1 {
		t.Fatalf("the verb ran %d times, want 1", got)
	}
	// A busy verb is not a script failure: the object was never disabled.
	if !k.store.item(10).ScriptEnabled {
		t.Fatal("a busy verb disabled the script")
	}
}

// Loading a script runs its top level, which costs the owner like a handler.
func TestExpensiveLoadIsChargedToTheOwner(t *testing.T) {
	k := cpuKit(t)
	src := k.script(&fakeScript{loadCost: 700 * time.Millisecond}) // 500 - 700 = -200ms
	k.store.addItem(cpuRoom, 10, "slowstart", kitBob, src)
	k.join(cpuRoom, "alice") // activating the room loads the script
	eng := k.engineOf(src)
	k.say(cpuRoom, "alice", "too soon")
	if got := eng.count("say"); got != 0 {
		t.Fatalf("a handler ran %d times right after an expensive load; the event should have been dropped", got)
	}
	if !strings.Contains(k.logOf(WorldOwnerItem, 10), "owner CPU budget exhausted") {
		t.Fatalf("the dropped event was not noted:\n%s", k.logOf(WorldOwnerItem, 10))
	}
	k.advance(4*time.Second + 100*time.Millisecond) // 200ms of debt at 50ms/s, with a margin
	k.say(cpuRoom, "alice", "now")
	if got := eng.count("say"); got != 1 {
		t.Fatalf("the script never ran after its owner's budget refilled (%d runs)", got)
	}
}

// The budget belongs to an item's creator, not to whoever triggered it, and a
// room script is charged to the room's owner.
func TestBudgetOwnerIsTheItemCreatorOrTheRoomOwner(t *testing.T) {
	k := cpuKit(t)
	src := k.script(k.slow(time.Second, "say"))
	k.store.addRoom(cpuRoom, "Workshop", kitCarol)
	k.store.setRoomScript(cpuRoom, src, true)
	k.store.addItem(cpuRoom, 10, "burner", kitBob, src)
	k.join(cpuRoom, "alice")
	k.say(cpuRoom, "alice", "go")
	if _, ok := k.rt.owners[kitAlice]; ok {
		t.Fatal("the member who spoke was charged")
	}
	if _, ok := k.rt.owners[kitCarol]; !ok {
		t.Fatal("the room owner was not charged for the room script")
	}
	if _, ok := k.rt.owners[kitBob]; !ok {
		t.Fatal("the item's creator was not charged for the item")
	}
	if k.rt.owners[kitBob].positive(k.clock.Now()) || k.rt.owners[kitCarol].positive(k.clock.Now()) {
		t.Fatal("expected both owners to be overspent")
	}
}

func TestBudgetCheckPrecedesTheHandlerForEveryEventKind(t *testing.T) {
	k := cpuKit(t)
	src := k.script(&fakeScript{verbs: []string{"poke"}, tick: 10, cost: 2 * time.Second}) // every event costs
	k.store.addItem(cpuRoom, 10, "burner", kitBob, src)
	alice := k.join(cpuRoom, "alice")
	eng := k.engineOf(src)
	base := len(eng.events) // the enter event ran and overspent the owner
	if base != 1 {
		t.Fatalf("setup: %v", eng.kinds())
	}
	k.say(cpuRoom, "alice", "x")
	k.examine(cpuRoom, 10, "alice")
	k.advance(10 * time.Second) // a tick is due
	drain(alice.Events)
	k.use(cpuRoom, 10, "alice", "poke")
	if got := systemLines(alice); !eq(got, "* burner is busy right now; try again in a moment.") {
		t.Fatalf("verb: alice was told %q, want the busy line", got)
	}
	if len(eng.events) != base {
		t.Fatalf("events reached an overspent owner's script: %v", eng.kinds())
	}
}
