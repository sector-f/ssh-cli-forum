package service

import (
	"context"
	"reflect"
	"testing"
	"time"
)

const verbsRoom = 1

func verbsKit(t *testing.T) *kit {
	t.Helper()
	k := newKit(t)
	k.store.addRoom(verbsRoom, "Workshop", kitAlice)
	return k
}

// promptly fails the test, instead of hanging it, if f does not return: a
// stand-in for "this must not wait for the run loop", which the kit does not pump.
func promptly(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not return", what)
	}
}

// Saving a script stores the verbs it declares, and a disabled or blank script
// stores an empty (known) list.
func TestSavingAScriptStoresItsVerbs(t *testing.T) {
	k := verbsKit(t)
	src := k.script(&fakeScript{verbs: []string{"read", "sign"}})
	k.store.addItem(verbsRoom, 10, "book", kitBob, "")
	bob := k.sessionFor(kitBob)
	ctx := context.Background()

	if err := k.await(func() error { return bob.SetItemScript(ctx, verbsRoom, "book", src, true) }); err != nil {
		t.Fatal(err)
	}
	if it := k.store.item(10); !it.VerbsKnown || !reflect.DeepEqual(it.Verbs, []string{"read", "sign"}) {
		t.Fatalf("stored verbs after saving = %v (known %v)", it.Verbs, it.VerbsKnown)
	}

	// Disabling stores an empty list; the source is kept.
	if err := bob.SetItemScript(ctx, verbsRoom, "book", src, false); err != nil {
		t.Fatal(err)
	}
	if it := k.store.item(10); !it.VerbsKnown || len(it.Verbs) != 0 || it.Script != src {
		t.Fatalf("after disabling: verbs %v known %v source %q", it.Verbs, it.VerbsKnown, it.Script)
	}

	// Re-enabling recomputes them.
	if err := k.await(func() error { return bob.SetItemScript(ctx, verbsRoom, "book", src, true) }); err != nil {
		t.Fatal(err)
	}
	if got := k.store.item(10).Verbs; !reflect.DeepEqual(got, []string{"read", "sign"}) {
		t.Fatalf("after re-enabling: %v", got)
	}

	// A blank script has none.
	if err := bob.SetItemScript(ctx, verbsRoom, "book", "  \n", true); err != nil {
		t.Fatal(err)
	}
	if it := k.store.item(10); !it.VerbsKnown || len(it.Verbs) != 0 {
		t.Fatalf("blank script: verbs %v known %v", it.Verbs, it.VerbsKnown)
	}
}

// ItemVerbs and ScriptInfo.Verbs answer from the stored list: no engine is built
// and the run loop (which this kit never pumps) is not involved.
func TestItemVerbsComeFromTheStoredListWithoutTheRuntime(t *testing.T) {
	k := verbsKit(t)
	src := k.script(&fakeScript{verbs: []string{"from-the-engine"}})
	k.store.addItem(verbsRoom, 10, "book", kitBob, src)
	it := k.store.item(10)
	it.Verbs, it.VerbsKnown = []string{"read", "sign"}, true
	carol, bob := k.sessionFor(kitCarol), k.sessionFor(kitBob)
	ctx := context.Background()

	var verbs []string
	var err error
	promptly(t, "ItemVerbs", func() { verbs, err = carol.ItemVerbs(ctx, verbsRoom, "book") })
	if err != nil || !reflect.DeepEqual(verbs, []string{"read", "sign"}) {
		t.Fatalf("ItemVerbs = %v, %v", verbs, err)
	}
	var info ScriptInfo
	promptly(t, "ItemScript", func() { info, err = bob.ItemScript(ctx, verbsRoom, "book") })
	if err != nil || !reflect.DeepEqual(info.Verbs, []string{"read", "sign"}) {
		t.Fatalf("ScriptInfo.Verbs = %v, %v", info.Verbs, err)
	}
	if len(k.engines) != 0 {
		t.Fatalf("%d engines were built to answer", len(k.engines))
	}

	// A disabled script and a plain item have none.
	k.store.setItemSource(10, src, false)
	if verbs, _ := carol.ItemVerbs(ctx, verbsRoom, "book"); len(verbs) != 0 {
		t.Fatalf("disabled script advertises %v", verbs)
	}
}

// A script saved before verbs were recorded (unknown, not "none") is asked of the
// runtime once; loading it there stores the list, after which nothing is asked.
func TestVerbsOfALegacyScriptAreBackfilledWhenTheRuntimeLoadsIt(t *testing.T) {
	k := verbsKit(t)
	src := k.script(&fakeScript{verbs: []string{"read", "sign"}})
	k.store.addItem(verbsRoom, 10, "book", kitBob, src) // VerbsKnown is false
	carol := k.sessionFor(kitCarol)
	ctx := context.Background()

	// The fallback: the idle room compiles a throwaway, and stores what it learned.
	var verbs []string
	if err := k.await(func() (err error) { verbs, err = carol.ItemVerbs(ctx, verbsRoom, "book"); return }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(verbs, []string{"read", "sign"}) {
		t.Fatalf("fallback verbs = %v", verbs)
	}
	if it := k.store.item(10); !it.VerbsKnown || !reflect.DeepEqual(it.Verbs, []string{"read", "sign"}) {
		t.Fatalf("the fallback did not store the verbs: %v known %v", it.Verbs, it.VerbsKnown)
	}
	built := len(k.engines)
	promptly(t, "ItemVerbs", func() { verbs, _ = carol.ItemVerbs(ctx, verbsRoom, "book") })
	if len(k.engines) != built || len(k.store.backfills) != 1 {
		t.Fatalf("the second answer cost %d engines and %d backfills", len(k.engines)-built, len(k.store.backfills)-1)
	}

	// Loading a legacy script into a room stores them too.
	k2 := verbsKit(t)
	src2 := k2.script(&fakeScript{verbs: []string{"wave"}})
	k2.store.addItem(verbsRoom, 20, "flag", kitBob, src2)
	k2.join(verbsRoom, "alice")
	if it := k2.store.item(20); !it.VerbsKnown || !reflect.DeepEqual(it.Verbs, []string{"wave"}) {
		t.Fatalf("loading did not backfill: %v known %v", it.Verbs, it.VerbsKnown)
	}
	// Known scripts are never written again.
	sub := k2.join(verbsRoom, "bob")
	k2.leave(sub)
	if len(k2.store.backfills) != 1 {
		t.Fatalf("backfill ran %d times, want once", len(k2.store.backfills))
	}
}

// The runtime backfills the source it loaded: if the author has saved a newer
// version meanwhile (which records its own verbs), the newer row is untouched.
func TestBackfillNeverClobbersAConcurrentSave(t *testing.T) {
	k := verbsKit(t)
	old := k.script(&fakeScript{verbs: []string{"old"}})
	newer := k.script(&fakeScript{verbs: []string{"new"}})
	k.store.addItem(verbsRoom, 10, "book", kitBob, old)
	stale := *k.store.item(10)

	// The author saves a new version (with its verbs known) before the runtime's
	// backfill of the old one lands.
	it := k.store.item(10)
	it.Script, it.Verbs, it.VerbsKnown = newer, []string{"new"}, true

	k.rt.backfillVerbs(stale, []string{"old"})
	if got := k.store.item(10); !reflect.DeepEqual(got.Verbs, []string{"new"}) || got.Script != newer {
		t.Fatalf("backfill clobbered a newer save: %+v", got)
	}
}
