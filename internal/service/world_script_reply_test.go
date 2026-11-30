package service

import (
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/script"
)

// Replies: output emitted while a verb or examine event is handled draws on its
// own, more generous bucket (ReplyBurst tokens, one per ReplyInterval); every
// other event uses the strict ambient bucket. Dropped lines are never queued.

const replyRoom = 1

// replyKit has item 10 ("parrot", bob's) that answers verbs and examines with
// four lines (say, emote, tell to the actor, and one more say) and answers every
// other event with one say. The ambient bucket holds 2 tokens and effectively
// never refills; the reply bucket holds 3 and earns one per 2 seconds.
func replyKit(t *testing.T, run func(ev script.Event, out script.Emitter) error) (*kit, WorldSubscription, string) {
	t.Helper()
	k := newKit(t, func(c *WorldScriptConfig) {
		c.OutputBurst, c.OutputInterval = 2, time.Hour
		c.ReplyBurst, c.ReplyInterval = 3, 2*time.Second
	})
	k.store.addRoom(replyRoom, "Workshop", kitAlice)
	if run == nil {
		run = func(ev script.Event, out script.Emitter) error {
			switch ev.Kind {
			case "verb", "examine":
				out.Say("reply say")
				out.Emote("reply emote")
				out.Tell(ev.Actor, "reply tell")
				out.Say("reply extra")
			default:
				out.Say("ambient " + ev.Kind)
			}
			return nil
		}
	}
	src := k.script(&fakeScript{verbs: []string{"hi"}, run: run, tick: 10})
	k.store.addItem(replyRoom, 10, "parrot", kitBob, src)
	sub := k.join(replyRoom, "alice")
	return k, sub, src
}

// exhaustAmbient spends the two ambient tokens (the join's enter, and one say).
func exhaustAmbient(k *kit, sub WorldSubscription) {
	k.say(replyRoom, "alice", "hello")
	if got := scriptLines(sub); len(got) != 2 {
		k.t.Fatalf("setup: ambient output = %q, want the enter and say lines", got)
	}
	k.say(replyRoom, "alice", "hello again")
	if got := scriptLines(sub); len(got) != 0 {
		k.t.Fatalf("setup: the ambient bucket still had tokens: %q", got)
	}
}

func eq(got []string, want ...string) bool { return strings.Join(got, "|") == strings.Join(want, "|") }

func TestVerbRepliesGoOutWhileTheAmbientBucketIsEmptyUpToTheReplyBurstThenAtTheReplyRate(t *testing.T) {
	k, sub, _ := replyKit(t, nil)
	exhaustAmbient(k, sub)

	// A member uses the item: say, emote and tell all count as replies, up to the
	// burst of 3; the fourth line is dropped.
	if err := k.use(replyRoom, 10, "alice", "hi"); err != nil {
		t.Fatal(err)
	}
	if got := scriptLines(sub); !eq(got, "[parrot]: reply say", "* parrot reply emote", "* parrot whispers to you: reply tell") {
		t.Fatalf("first reply = %q, want its first three lines", got)
	}
	// Replies are dropped, not queued, once the burst is gone.
	if err := k.use(replyRoom, 10, "alice", "hi"); err != nil {
		t.Fatal(err)
	}
	if got := scriptLines(sub); len(got) != 0 {
		t.Fatalf("second reply = %q, want none (no token yet)", got)
	}
	// One token per ReplyInterval, to the millisecond.
	k.advance(2*time.Second - time.Millisecond)
	k.use(replyRoom, 10, "alice", "hi")
	if got := scriptLines(sub); len(got) != 0 {
		t.Fatalf("a reply 1ms before the token was earned: %q", got)
	}
	k.advance(time.Millisecond)
	k.use(replyRoom, 10, "alice", "hi")
	if got := scriptLines(sub); !eq(got, "[parrot]: reply say") {
		t.Fatalf("after one interval got %q, want exactly one line", got)
	}
	// Dropped lines never come back later (the reply bucket refills, the ambient
	// bucket is still empty at the 10s tick, and nothing was queued in between).
	k.advance(10 * time.Second)
	if got := scriptLines(sub); len(got) != 0 {
		t.Fatalf("throttled replies were delivered late: %q", got)
	}
}

func TestExamineRepliesUseTheReplyBucketToo(t *testing.T) {
	k, sub, _ := replyKit(t, nil)
	exhaustAmbient(k, sub)
	k.examine(replyRoom, 10, "alice")
	if got := scriptLines(sub); !eq(got, "[parrot]: reply say", "* parrot reply emote", "* parrot whispers to you: reply tell") {
		t.Fatalf("examine reply = %q, want three lines", got)
	}
	k.examine(replyRoom, 10, "alice")
	if got := scriptLines(sub); len(got) != 0 {
		t.Fatalf("a second examine at once produced %q", got)
	}
	k.advance(4 * time.Second) // two tokens
	k.examine(replyRoom, 10, "alice")
	if got := scriptLines(sub); !eq(got, "[parrot]: reply say", "* parrot reply emote") {
		t.Fatalf("after two intervals an examine produced %q, want two lines", got)
	}
}

// Anything that is not a member acting on the item is ambient, however much the
// reply bucket holds.
func TestOtherEventsStillUseTheStrictBucket(t *testing.T) {
	k, sub, _ := replyKit(t, nil)
	exhaustAmbient(k, sub) // the reply bucket is still full
	bob := k.join(replyRoom, "carol")
	drain(bob.Events)
	k.say(replyRoom, "alice", "say event") // say
	k.leave(bob)                           // leave (the enter was dropped above)
	k.join(replyRoom, "carol")             // enter
	k.advance(30 * time.Second)            // ticks are due at 10s, 20s, 30s
	if got := scriptLines(sub); len(got) != 0 {
		t.Fatalf("say/enter/leave/tick output got through the empty ambient bucket: %q", got)
	}
	// The reply bucket was never touched: a reply still gets its full burst.
	if err := k.use(replyRoom, 10, "alice", "hi"); err != nil {
		t.Fatal(err)
	}
	if got := scriptLines(sub); len(got) != 3 {
		t.Fatalf("reply after ambient attempts = %q, want a full burst of 3", got)
	}
}

func TestAmbientAndReplyBucketsAreIndependent(t *testing.T) {
	k, sub, _ := replyKit(t, nil)
	// Exhaust the reply bucket first: the ambient bucket is still full.
	k.use(replyRoom, 10, "alice", "hi")
	k.use(replyRoom, 10, "alice", "hi")
	drain(sub.Events)
	k.say(replyRoom, "alice", "hello")
	got := scriptLines(sub)
	if !eq(got, "[parrot]: ambient say") { // the enter at join already took one of the two tokens
		t.Fatalf("ambient output with an empty reply bucket = %q, want its remaining token", got)
	}
	// And the other way round: ambient spam drained the ambient bucket, replies are unharmed
	// (that is TestVerbRepliesGoOut...). Once both have refilled they work again side by side.
	k.advance(2 * time.Second)
	k.use(replyRoom, 10, "alice", "hi")
	if got := scriptLines(sub); !eq(got, "[parrot]: reply say") {
		t.Fatalf("reply after refill = %q", got)
	}
}

func TestReplyStateSurvivesReload(t *testing.T) {
	k, sub, _ := replyKit(t, nil)
	k.use(replyRoom, 10, "alice", "hi") // spends the whole reply burst
	drain(sub.Events)
	k.rt.Reload(replyRoom)
	k.pump()
	k.use(replyRoom, 10, "alice", "hi")
	if got := scriptLines(sub); len(got) != 0 {
		t.Fatalf("a reload refilled the reply bucket: %q", got)
	}
	// And so does emptying and refilling the room.
	k.leave(sub)
	sub = k.join(replyRoom, "alice")
	drain(sub.Events)
	k.use(replyRoom, 10, "alice", "hi")
	if got := scriptLines(sub); len(got) != 0 {
		t.Fatalf("reactivating the room refilled the reply bucket: %q", got)
	}
}

// The reply mark is cleared when the handler returns, including when it fails.
func TestReplyMarkIsClearedAfterAHandlerError(t *testing.T) {
	k, sub, _ := replyKit(t, func(ev script.Event, out script.Emitter) error {
		out.Say("from " + ev.Kind)
		if ev.Kind == "verb" || ev.Kind == "examine" {
			return errPlain
		}
		return nil
	})
	exhaustAmbient(k, sub) // enter and say used both ambient tokens
	k.use(replyRoom, 10, "alice", "hi")
	msgs := drain(sub.Events)
	var said []string
	for _, m := range msgs {
		if m.fromScript && m.Kind == WorldEventSay {
			said = append(said, m.Username+": "+m.Body)
		}
	}
	if !eq(said, "[parrot]: from verb") {
		t.Fatalf("a failing verb's line was lost: %q", said)
	}
	var told []string
	for _, m := range msgs {
		if m.fromScript && m.Kind == WorldEventEmote && m.Username == "" {
			told = append(told, m.Body)
		}
	}
	if !eq(told, "* parrot did not respond (its script failed).") {
		t.Fatalf("the invoker was told %q", told)
	}
	k.examine(replyRoom, 10, "alice")
	drain(sub.Events)
	if k.rt.findObject(replyRoom, objectKey{WorldOwnerItem, 10}).emitter.reply {
		t.Fatal("the reply mark was left set after a failing handler")
	}
	// A later ambient event with the same output must hit the (empty) strict bucket.
	k.say(replyRoom, "alice", "after the error")
	if got := scriptLines(sub); len(got) != 0 {
		t.Fatalf("an ambient event used the reply bucket after a failed reply: %q", got)
	}
}

// Each bucket tells the author once per episode, in its own words.
func TestThrottleLogLinesAreSeparatePerBucket(t *testing.T) {
	k, sub, _ := replyKit(t, nil)
	exhaustAmbient(k, sub)
	for i := 0; i < 3; i++ {
		k.say(replyRoom, "alice", "more")
	}
	log := k.logOf(WorldOwnerItem, 10)
	if n := strings.Count(log, "may speak once every 1h0m0s (burst 2)"); n != 1 {
		t.Fatalf("ambient throttle noted %d times, want once:\n%s", n, log)
	}
	if strings.Contains(log, "reply output throttled") {
		t.Fatalf("the reply throttle was reported before any reply was dropped:\n%s", log)
	}
	for i := 0; i < 4; i++ {
		k.use(replyRoom, 10, "alice", "hi")
	}
	log = k.logOf(WorldOwnerItem, 10)
	if n := strings.Count(log, "reply output throttled: this object may answer once every 2s (burst 3)"); n != 1 {
		t.Fatalf("reply throttle noted %d times, want once for the episode:\n%s", n, log)
	}
	if n := strings.Count(log, "may speak once every"); n != 1 {
		t.Fatalf("replies changed the ambient throttle's log (%d notes):\n%s", n, log)
	}
	// A reply that gets through ends the reply episode; the next drop is a new note.
	k.advance(2 * time.Second)
	k.use(replyRoom, 10, "alice", "hi") // one line out, three dropped
	if n := strings.Count(k.logOf(WorldOwnerItem, 10), "reply output throttled"); n != 2 {
		t.Fatalf("a second reply episode was noted %d times in total, want 2", n)
	}
}

// Replies cost the owner's CPU budget like any handler, and the budget check
// comes first: a reply to a busy owner is refused, whatever the reply bucket holds.
func TestRepliesStillChargeAndRespectTheOwnerBudget(t *testing.T) {
	k, sub, _ := replyKit(t, nil)
	slow := k.script(&fakeScript{verbs: []string{"hi"}, run: func(ev script.Event, out script.Emitter) error {
		if ev.Kind == "verb" {
			out.Say("done")
			k.clock.Elapse(2 * time.Second)
		}
		return nil
	}})
	k.store.addItem(replyRoom, 11, "anvil", kitCarol, slow)
	k.rt.Reload(replyRoom)
	k.pump()
	if err := k.use(replyRoom, 11, "alice", "hi"); err != nil {
		t.Fatal(err)
	}
	drain(sub.Events)
	k.use(replyRoom, 11, "alice", "hi")
	if got := systemLines(sub); !eq(got, "* anvil is busy right now; try again in a moment.") {
		t.Fatalf("second use: alice was told %q, want the busy line: the first reply overspent carol's budget", got)
	}
}

func TestReplyDefaults(t *testing.T) {
	cfg := WorldScriptConfig{}.withDefaults()
	if cfg.ReplyInterval != time.Second || cfg.ReplyBurst != 5 {
		t.Fatalf("reply defaults = %v / %d, want 1s / 5", cfg.ReplyInterval, cfg.ReplyBurst)
	}
	if cfg.OutputInterval != 5*time.Second || cfg.OutputBurst != 5 {
		t.Fatalf("ambient defaults changed: %v / %d", cfg.OutputInterval, cfg.OutputBurst)
	}
}
