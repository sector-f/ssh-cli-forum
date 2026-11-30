package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/script"
)

// Nothing a member's command does waits for the run loop. This test wedges the
// loop inside a handler (on a running runtime, with a real goroutine) and checks
// that the commands members use all still come back; the failure deadlines only
// turn a hang into a failure message, nothing waits on them.
func TestMemberCommandsDoNotWaitForTheRunLoop(t *testing.T) {
	k := newKit(t)
	const room = 1
	k.store.addRoom(room, "Workshop", kitAlice)

	entered, release := make(chan struct{}), make(chan struct{})
	var enterOnce, releaseOnce sync.Once
	freeTheLoop := func() { releaseOnce.Do(func() { close(release) }) }

	blocker := k.script(&fakeScript{run: func(ev script.Event, _ script.Emitter) error {
		if ev.Kind == "say" {
			enterOnce.Do(func() { close(entered) })
			<-release
		}
		return nil
	}})
	book := k.script(&fakeScript{verbs: []string{"sign"}, run: func(ev script.Event, out script.Emitter) error {
		if ev.Kind == "verb" {
			out.Say("signed by " + ev.Actor)
		}
		return nil
	}})
	legacy := k.script(&fakeScript{verbs: []string{"wave"}})
	replacement := k.script(&fakeScript{verbs: []string{"hello"}})

	k.store.addItem(room, 10, "blocker", kitBob, blocker)
	k.store.addItem(room, 11, "book", kitBob, book)
	k.store.item(11).Verbs, k.store.item(11).VerbsKnown = []string{"sign"}, true
	k.store.addItem(room, 12, "plain", kitBob, "")
	k.store.addItem(room, 13, "legacy", kitBob, legacy)

	// Registered after newKit's cleanup, so it runs first: the loop must be free
	// before the runtime is stopped.
	t.Cleanup(freeTheLoop)
	k.rt.Start(context.Background())
	ctx := context.Background()

	alice, aliceSub := k.sessionFor(kitAlice), WorldSubscription{}
	var err error
	if aliceSub, err = alice.JoinRoom(ctx, room); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(aliceSub.Cancel)
	carol, bob := k.sessionFor(kitCarol), k.sessionFor(kitBob)
	if err := k.rt.Sync(ctx); err != nil { // the room is loaded
		t.Fatal(err)
	}
	// Legacy rows are backfilled when the room loads; forget that so the lookup below
	// takes the fallback path.
	k.store.mu.Lock()
	k.store.item(13).Verbs, k.store.item(13).VerbsKnown = nil, false
	k.store.mu.Unlock()

	// Wedge the loop: speaking reaches the blocker's on_say, which never returns.
	if err := alice.Say(ctx, room, "hello"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop never reached the blocking handler")
	}

	var verbs, legacyVerbs []string
	var info ScriptInfo
	for _, c := range []struct {
		name string
		call func() error
	}{
		{"UseItem", func() error { return alice.UseItem(ctx, room, "book", "sign", []string{"x"}) }},
		{"ItemVerbs", func() (err error) { verbs, err = carol.ItemVerbs(ctx, room, "book"); return }},
		{"ItemVerbs of a legacy script", func() (err error) { legacyVerbs, err = carol.ItemVerbs(ctx, room, "legacy"); return }},
		{"ExamineItem", func() (err error) { _, err = carol.ExamineItem(ctx, room, "book"); return }},
		{"SetItemScript (compile check)", func() error { return bob.SetItemScript(ctx, room, "plain", replacement, true) }},
		{"ItemScript", func() (err error) { info, err = bob.ItemScript(ctx, room, "plain"); return }},
		{"IgnoreItem", func() error { return carol.IgnoreItem(ctx, room, "book") }},
		{"UnignoreItem", func() (err error) { _, err = carol.UnignoreItem(ctx, room, "book"); return }},
		{"GetItemBySlug", func() (err error) { _, err = carol.GetItemBySlug(ctx, room, "book"); return }},
		{"ListItems", func() (err error) { _, err = carol.ListItems(ctx, room); return }},
	} {
		var got error
		promptly(t, c.name, func() { got = c.call() })
		if got != nil {
			t.Fatalf("%s = %v", c.name, got)
		}
	}
	if len(verbs) != 1 || verbs[0] != "sign" {
		t.Fatalf("ItemVerbs = %v", verbs)
	}
	if len(legacyVerbs) != 1 || legacyVerbs[0] != "wave" {
		t.Fatalf("ItemVerbs of a legacy script = %v", legacyVerbs)
	}
	if !info.Enabled || len(info.Verbs) != 1 || info.Verbs[0] != "hello" {
		t.Fatalf("the saved script's info = %+v", info)
	}

	// Release the loop: the queued verb now runs and produces its output.
	freeTheLoop()
	if err := k.rt.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range scriptLines(aliceSub) {
		got = append(got, line)
	}
	if !contains(got, "[book]: signed by alice") {
		t.Fatalf("the queued verb never produced its output; alice saw %q", got)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// At most two save-time compiles run at once; the rest wait their turn, and a
// waiting caller can give up through its context.
func TestCompileChecksAreBoundedAndRespectTheContext(t *testing.T) {
	k := newKit(t)
	proceed := make(chan struct{})
	started := make(chan struct{}, 8)
	var active, peak atomic.Int32
	k.rt.newScript = func(string, script.Options, script.Store, script.Emitter) (scriptEngine, error) {
		n := active.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		started <- struct{}{}
		<-proceed
		active.Add(-1)
		return &fakeEngine{spec: &fakeScript{}, kit: k}, nil
	}

	const callers = 5
	results := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			_, err := k.rt.CheckSource(context.Background(), "x = 1")
			results <- err
		}()
	}
	for i := 0; i < maxConcurrentCompiles; i++ {
		<-started // two compiles are in flight...
	}
	if got := len(k.rt.compileSlots); got != maxConcurrentCompiles {
		t.Fatalf("%d slots in use, want %d", got, maxConcurrentCompiles)
	}

	// ...so a caller whose context ends gives up instead of waiting.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := k.rt.CheckSource(cancelled, "x = 2"); !errors.Is(err, context.Canceled) {
		t.Fatalf("CheckSource with a cancelled context and no free slot = %v, want context.Canceled", err)
	}

	close(proceed) // everything drains
	for i := 0; i < callers; i++ {
		if err := <-results; err != nil {
			t.Fatalf("CheckSource = %v", err)
		}
	}
	if p := peak.Load(); p > maxConcurrentCompiles {
		t.Fatalf("%d compiles ran at once, want at most %d", p, maxConcurrentCompiles)
	}
}
