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
// stores an empty list.
func TestSavingAScriptStoresItsVerbs(t *testing.T) {
	k := verbsKit(t)
	src := k.script(&fakeScript{verbs: []string{"read", "sign"}})
	k.store.addItem(verbsRoom, 10, "book", kitBob, "")
	bob := k.sessionFor(kitBob)
	ctx := context.Background()

	if err := k.await(func() error { return bob.SetItemScript(ctx, verbsRoom, "book", src, true) }); err != nil {
		t.Fatal(err)
	}
	if it := k.store.item(10); !reflect.DeepEqual(it.Verbs, []string{"read", "sign"}) {
		t.Fatalf("stored verbs after saving = %v", it.Verbs)
	}

	// Disabling stores an empty list; the source is kept.
	if err := bob.SetItemScript(ctx, verbsRoom, "book", src, false); err != nil {
		t.Fatal(err)
	}
	if it := k.store.item(10); len(it.Verbs) != 0 || it.Script != src {
		t.Fatalf("after disabling: verbs %v source %q", it.Verbs, it.Script)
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
	if it := k.store.item(10); len(it.Verbs) != 0 {
		t.Fatalf("blank script: verbs %v", it.Verbs)
	}
}

// ItemVerbs and ScriptInfo.Verbs answer from the stored list: no engine is built
// and the run loop (which this kit never pumps) is not involved.
func TestItemVerbsComeFromTheStoredListWithoutTheRuntime(t *testing.T) {
	k := verbsKit(t)
	src := k.script(&fakeScript{verbs: []string{"from-the-engine"}})
	k.store.addItem(verbsRoom, 10, "book", kitBob, src)
	k.store.item(10).Verbs = []string{"read", "sign"}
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
