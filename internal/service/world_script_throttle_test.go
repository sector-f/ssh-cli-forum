package service

import (
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/script"
)

// The per-object output throttle: a token bucket of OutputBurst tokens earning
// one per OutputInterval; lines without a token are dropped, never queued. The
// engine's own per-handler cap (MaxEmits) is not modelled by the fake engine.

const throttleRoom = 1

// throttleKit has item 10 (bob's) running the given handler, and alice present.
func throttleKit(t *testing.T, burst int, interval time.Duration, run func(ev script.Event, out script.Emitter) error) (*kit, WorldSubscription) {
	t.Helper()
	k := newKit(t, func(c *WorldScriptConfig) { c.OutputBurst, c.OutputInterval = burst, interval })
	k.store.addRoom(throttleRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{run: run})
	k.store.addItem(throttleRoom, 10, "chatty", kitBob, src)
	sub := k.join(throttleRoom, "alice")
	drain(sub.Events)
	return k, sub
}

// sayLines is a handler that, on a say event, emits n say lines.
func sayLines(n int) func(script.Event, script.Emitter) error {
	return func(ev script.Event, out script.Emitter) error {
		if ev.Kind == "say" {
			speak(out, n)
		}
		return nil
	}
}

func TestOutputBurstIsEnforcedAcrossEventsAndDroppedLinesAreGone(t *testing.T) {
	k, sub := throttleKit(t, 7, time.Hour, sayLines(3))
	var got int
	for i := 0; i < 4; i++ {
		k.say(throttleRoom, "alice", "go")
		got += len(scriptLines(sub))
	}
	if got != 7 {
		t.Fatalf("4 events of 3 lines produced %d lines, want the burst of 7", got)
	}
	// Dropped means gone: a later refill does not replay anything, it only earns tokens.
	k.advance(time.Hour) // exactly one token
	if lines := scriptLines(sub); len(lines) != 0 {
		t.Fatalf("throttled lines were delivered late: %q", lines)
	}
	k.say(throttleRoom, "alice", "go")
	if lines := scriptLines(sub); len(lines) != 1 || lines[0] != "[chatty]: line 1" {
		t.Fatalf("after one interval got %q, want exactly one fresh line", lines)
	}
	log := k.logOf(WorldOwnerItem, 10)
	if n := strings.Count(log, "output throttled"); n != 2 { // the first episode, then the one after the refill
		t.Fatalf("log mentions the throttle %d times, want once per episode (2):\n%s", n, log)
	}
	if !strings.Contains(log, "once every 1h0m0s (burst 7)") {
		t.Fatalf("log does not explain the rule:\n%s", log)
	}
}

func TestOutputThrottleLogsOncePerEpisode(t *testing.T) {
	k, _ := throttleKit(t, 2, time.Hour, sayLines(5))
	for i := 0; i < 10; i++ {
		k.say(throttleRoom, "alice", "go")
	}
	if n := strings.Count(k.logOf(WorldOwnerItem, 10), "output throttled"); n != 1 {
		t.Fatalf("log mentions the throttle %d times for one long episode, want 1", n)
	}
}

func TestOutputTellSharesTheBucketAndRefillsExactly(t *testing.T) {
	k, alice := throttleKit(t, 3, 300*time.Millisecond, func(ev script.Event, out script.Emitter) error {
		if ev.Kind == "say" {
			out.Say("a")
			out.Tell(ev.Actor, "b")
			out.Emote("c")
			out.Tell(ev.Actor, "d")
		}
		return nil
	})
	carol := k.join(throttleRoom, "carol")
	drain(carol.Events)
	drain(alice.Events)
	k.say(throttleRoom, "alice", "hi")
	got := scriptLines(alice)
	want := []string{"[chatty]: a", "* chatty whispers to you: b", "* chatty c"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("alice got %q, want say, whisper, emote (the fourth line is dropped)", got)
	}
	// carol sees the public lines but never alice's whisper.
	for _, line := range scriptLines(carol) {
		if strings.Contains(line, "whispers") {
			t.Fatalf("carol overheard %q", line)
		}
	}
	k.advance(299 * time.Millisecond)
	k.say(throttleRoom, "alice", "early")
	if got := scriptLines(alice); len(got) != 0 {
		t.Fatalf("spoke %q after 299ms, before a token was earned", got)
	}
	k.advance(time.Millisecond)
	k.say(throttleRoom, "alice", "again")
	if got := scriptLines(alice); len(got) != 1 || got[0] != "[chatty]: a" {
		t.Fatalf("after 300ms got %q, want exactly the first line", got)
	}
}

// A line that is rejected (empty, too long, control characters) costs nothing.
func TestRejectedLinesCostNoToken(t *testing.T) {
	k, sub := throttleKit(t, 2, time.Hour, func(ev script.Event, out script.Emitter) error {
		if ev.Kind == "say" {
			out.Say("")
			out.Say("bad\x1b[2Jline")
			out.Emote("   ")
			out.Say("good 1")
			out.Say("good 2")
			out.Say("third, throttled")
		}
		return nil
	})
	k.say(throttleRoom, "alice", "go")
	got := scriptLines(sub)
	if len(got) != 2 || got[0] != "[chatty]: good 1" || got[1] != "[chatty]: good 2" {
		t.Fatalf("got %q, want both good lines (rejected ones must not spend tokens)", got)
	}
	log := k.logOf(WorldOwnerItem, 10)
	if strings.Count(log, "output rejected") != 3 {
		t.Fatalf("log should note the three rejected lines:\n%s", log)
	}
}

// The bucket belongs to the object, not to one activation of it.
func TestOutputThrottleSurvivesReloadAndReactivation(t *testing.T) {
	k, sub := throttleKit(t, 3, time.Hour, sayLines(1))
	for i := 0; i < 3; i++ {
		k.say(throttleRoom, "alice", "go")
	}
	if got := len(scriptLines(sub)); got != 3 {
		t.Fatalf("burst produced %d lines, want 3", got)
	}
	// Re-saving reloads the room's scripts with fresh engines and emitters.
	k.rt.Reload(throttleRoom)
	k.pump()
	k.say(throttleRoom, "alice", "after reload")
	if got := scriptLines(sub); len(got) != 0 {
		t.Fatalf("object spoke after a reload despite an empty bucket: %q", got)
	}
	// So does emptying the room and coming back.
	k.leave(sub)
	sub = k.join(throttleRoom, "alice")
	drain(sub.Events)
	k.say(throttleRoom, "alice", "after reactivation")
	if got := scriptLines(sub); len(got) != 0 {
		t.Fatalf("object spoke after the room reactivated despite an empty bucket: %q", got)
	}
	if !strings.Contains(k.logOf(WorldOwnerItem, 10), "output throttled") {
		t.Fatalf("log does not mention the throttle:\n%s", k.logOf(WorldOwnerItem, 10))
	}
}

// Forget (an item was deleted) is what releases the throttle state.
func TestForgetDropsTheThrottleAndTheLog(t *testing.T) {
	k, sub := throttleKit(t, 1, time.Hour, sayLines(1))
	k.say(throttleRoom, "alice", "go")
	k.say(throttleRoom, "alice", "go") // throttled: logs
	drain(sub.Events)
	if len(k.rt.limits) != 1 || k.logOf(WorldOwnerItem, 10) == "" {
		t.Fatal("setup: expected a bucket and a log")
	}
	k.rt.Forget(WorldOwnerItem, 10)
	k.pump()
	if len(k.rt.limits) != 0 || k.logOf(WorldOwnerItem, 10) != "" {
		t.Fatalf("Forget left state behind: %d buckets, log %q", len(k.rt.limits), k.logOf(WorldOwnerItem, 10))
	}
}

// What a script says is never fed back to scripts (including itself).
func TestScriptOutputIsNotFedBackToScripts(t *testing.T) {
	k, sub := throttleKit(t, 100, time.Millisecond, sayLines(1))
	k.say(throttleRoom, "alice", "go")
	eng := k.engineOf(k.store.item(10).Script)
	if got := eng.count("say"); got != 1 {
		t.Fatalf("handler saw %d say events, want only the human one (feedback loop?)", got)
	}
	if lines := scriptLines(sub); len(lines) != 1 {
		t.Fatalf("lines: %q", lines)
	}
}

// Output is stamped with the runtime's clock and attributed to the source item.
func TestScriptOutputCarriesTheItemAndTheRuntimeClock(t *testing.T) {
	k, sub := throttleKit(t, 5, time.Hour, sayLines(1))
	k.advance(90 * time.Minute)
	k.say(throttleRoom, "alice", "go")
	var m WorldMessage
	for _, got := range drain(sub.Events) {
		if got.fromScript {
			m = got
		}
	}
	if m.SourceItemID != 10 || !m.Timestamp.Equal(k.clock.Now()) {
		t.Fatalf("message = %+v; want source item 10 stamped %v", m, k.clock.Now())
	}
}
