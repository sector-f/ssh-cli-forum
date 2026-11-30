package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/script"
)

// --- Sync, on a started runtime -----------------------------------------------------

// startedService is a WorldService on the kit's fake store and engines whose run
// loop really runs, for the tests of Sync itself.
func startedService(t *testing.T, run func(script.Event, script.Emitter) error) (*WorldService, *kit) {
	t.Helper()
	k := newKit(t)
	k.store.addRoom(1, "Workshop", kitAlice)
	src := k.script(&fakeScript{run: run})
	k.store.addItem(1, 10, "counter", kitBob, src)
	svc := &WorldService{store: k.store, hub: k.hub, runtime: k.rt}
	k.rt.Start(context.Background())
	return svc, k
}

func TestSyncReturnsOnlyAfterEarlierEventsWereHandled(t *testing.T) {
	var handled int
	svc, k := startedService(t, func(ev script.Event, _ script.Emitter) error {
		if ev.Kind == "say" {
			handled++ // only the run loop touches it; the test reads it after Sync
		}
		return nil
	})
	ctx := context.Background()
	sub := k.hub.Join(ctx, 1, 9001, kitAlice, "alice")
	defer sub.Cancel()
	const n = 40
	for i := 0; i < n; i++ {
		k.hub.Publish(WorldMessage{RoomID: 1, UserID: kitAlice, Username: "alice", Body: "tick", Timestamp: k.clock.Now()})
		if i%10 == 9 {
			if err := svc.Sync(ctx); err != nil {
				t.Fatal(err)
			}
			if handled != i+1 {
				t.Fatalf("after %d events and a sync the handler had run %d times", i+1, handled)
			}
		}
	}
}

func TestSyncAfterCloseReportsTheRuntimeStopped(t *testing.T) {
	svc, _ := startedService(t, nil)
	ctx := context.Background()
	if err := svc.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	svc.Close()
	for i := 0; i < 20; i++ { // the inbox may still have room: it must never "succeed"
		if err := svc.Sync(ctx); !errors.Is(err, ErrScriptRuntimeStopped) {
			t.Fatalf("Sync after Close = %v, want ErrScriptRuntimeStopped", err)
		}
	}
}

func TestSyncHonoursItsContext(t *testing.T) {
	svc, _ := startedService(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := svc.Sync(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("Sync with a cancelled context = %v", err)
	}
}

func TestSyncIsSafeFromManyGoroutines(t *testing.T) {
	var handled int
	svc, k := startedService(t, func(ev script.Event, _ script.Emitter) error {
		if ev.Kind == "say" {
			handled++
		}
		return nil
	})
	ctx := context.Background()
	sub := k.hub.Join(ctx, 1, 9001, kitAlice, "alice")
	defer sub.Cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if err := svc.Sync(ctx); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	for i := 0; i < 50; i++ {
		k.hub.Publish(WorldMessage{RoomID: 1, UserID: kitAlice, Username: "alice", Body: "tick", Timestamp: k.clock.Now()})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("Sync from a goroutine: %v", err)
	}
	if err := svc.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if handled != 50 {
		t.Fatalf("handler ran %d times, want 50", handled)
	}
}

// --- other behaviour that used to be checked through real Lua --------------------------

// A script's memory is capped at MaxStateKeys distinct keys; the failure reaches
// its author's log.
func TestObjectMemoryIsBoundedAndFailuresReachTheLog(t *testing.T) {
	k := newKit(t)
	k.store.addRoom(1, "Workshop", kitAlice)
	var eng *fakeEngine
	src := k.script(&fakeScript{run: func(ev script.Event, _ script.Emitter) error {
		if ev.Kind != "say" {
			return nil
		}
		for i := 1; i <= 100; i++ {
			if err := eng.store.Set(fmt.Sprintf("k%d", i), "1"); err != nil {
				return err
			}
		}
		return nil
	}})
	k.store.addItem(1, 10, "broken", kitBob, src)
	k.join(1, "alice")
	eng = k.engineOf(src)
	k.say(1, "alice", "anyone?")
	if n, _ := k.store.CountWorldObjectState(context.Background(), WorldOwnerItem, 10); n != k.rt.cfg.MaxStateKeys || n != 64 {
		t.Fatalf("stored %d memory keys, want the cap of 64", n)
	}
	if log := k.logOf(WorldOwnerItem, 10); !strings.Contains(log, "memory is full") {
		t.Fatalf("author log lacks the failure:\n%s", log)
	}
	// Overwriting an existing key is still allowed at the cap.
	if err := eng.store.Set("k1", "2"); err != nil {
		t.Fatalf("overwriting at the cap: %v", err)
	}
}

// What a script says in answer to examine goes to the examiner alone.
func TestOnExamineTellsOnlyTheExaminer(t *testing.T) {
	k := newKit(t)
	k.store.addRoom(1, "Workshop", kitAlice)
	src := k.script(&fakeScript{run: func(ev script.Event, out script.Emitter) error {
		if ev.Kind == "examine" {
			out.Tell(ev.Actor, "psst, "+ev.Actor)
		}
		return nil
	}})
	k.store.addItem(1, 10, "statue", kitBob, src)
	alice, bob := k.join(1, "alice"), k.join(1, "bob")
	drain(alice.Events)
	drain(bob.Events)
	k.examine(1, 10, "alice")
	if got := scriptLines(alice); len(got) != 1 || got[0] != "* statue whispers to you: psst, alice" {
		t.Fatalf("alice got %q", got)
	}
	if got := scriptLines(bob); len(got) != 0 {
		t.Fatalf("bob overheard %q", got)
	}
}

// The system line for a failed verb goes to the invoker alone.
func TestVerbFailureLineGoesOnlyToTheInvoker(t *testing.T) {
	k := newKit(t)
	k.store.addRoom(1, "Workshop", kitAlice)
	src := k.script(&fakeScript{verbs: []string{"boom"}, run: func(ev script.Event, _ script.Emitter) error {
		if ev.Kind == "verb" {
			return errPlain
		}
		return nil
	}})
	k.store.addItem(1, 10, "calc", kitBob, src)
	alice, bob := k.join(1, "alice"), k.join(1, "bob")
	drain(alice.Events)
	drain(bob.Events)
	k.use(1, 10, "alice", "boom")
	var told []WorldMessage
	for _, m := range drain(alice.Events) {
		if isSystemLine(m) {
			told = append(told, m)
		}
	}
	if len(told) != 1 || told[0].Body != "* calc did not respond (its script failed)." || told[0].SourceItemID != 0 || told[0].Username != "" {
		t.Fatalf("alice was told %+v", told)
	}
	if got := drain(bob.Events); len(got) != 0 {
		t.Fatalf("bob saw %+v", got)
	}
}
