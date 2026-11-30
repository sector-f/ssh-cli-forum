package sqlite

import (
	"reflect"
	"testing"
)

const guestbookVerbs = `
verbs = {
  sign = function(ev) room.say("signed") end,
  read = function(ev) room.say("read") end,
}
`

func (w *scriptWorld) storedVerbs(slug string) (raw *string) {
	w.t.Helper()
	var v *string
	if err := w.store.db.QueryRow("SELECT script_verbs FROM world_items WHERE slug = ?", slug).Scan(&v); err != nil {
		w.t.Fatal(err)
	}
	return v
}

// Saving a script stores the verbs it declares, as JSON; the item and the
// script info carry them without starting anything.
func TestSavingAScriptStoresItsVerbs(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("guestbook", guestbookVerbs)

	if raw := w.storedVerbs("guestbook"); raw == nil || *raw != `["read","sign"]` {
		t.Fatalf("stored verbs = %v, want [\"read\",\"sign\"]", raw)
	}
	if !item.VerbsKnown || !reflect.DeepEqual(item.Verbs, []string{"read", "sign"}) {
		t.Fatalf("item verbs = %v (known %v)", item.Verbs, item.VerbsKnown)
	}
	info, err := w.bob.ItemScript(w.ctx, w.room.ID, "guestbook")
	if err != nil || !reflect.DeepEqual(info.Verbs, []string{"read", "sign"}) {
		t.Fatalf("ScriptInfo.Verbs = %v, %v", info.Verbs, err)
	}

	// Disabling stores "known: none"; so does saving a blank script.
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "guestbook", guestbookVerbs, false); err != nil {
		t.Fatal(err)
	}
	if raw := w.storedVerbs("guestbook"); raw == nil || *raw != "[]" {
		t.Fatalf("stored verbs after disabling = %v, want []", raw)
	}
	if verbs, err := w.carol.ItemVerbs(w.ctx, w.room.ID, "guestbook"); err != nil || len(verbs) != 0 {
		t.Fatalf("ItemVerbs of a disabled script = %v, %v", verbs, err)
	}
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "guestbook", "", true); err != nil {
		t.Fatal(err)
	}
	if raw := w.storedVerbs("guestbook"); raw == nil || *raw != "[]" {
		t.Fatalf("stored verbs after a blank script = %v, want []", raw)
	}

	// A script with no verbs is known to have none (not NULL).
	w.item("plain", "tick = 30")
	if raw := w.storedVerbs("plain"); raw == nil || *raw != "[]" {
		t.Fatalf("a script without verbs stored %v, want []", raw)
	}
}

// A script saved before verbs were recorded has NULL. Asking for its verbs works
// (the runtime answers once), and loading it into a room records them.
func TestLegacyScriptVerbsAreBackfilledOnLoad(t *testing.T) {
	w := newScriptWorld(t)
	w.item("guestbook", guestbookVerbs)
	if _, err := w.store.db.Exec("UPDATE world_items SET script_verbs = NULL"); err != nil {
		t.Fatal(err)
	}

	// Fallback while the room is idle: answered by a throwaway compile, and the
	// answer is stored.
	verbs, err := w.carol.ItemVerbs(w.ctx, w.room.ID, "guestbook")
	if err != nil || !reflect.DeepEqual(verbs, []string{"read", "sign"}) {
		t.Fatalf("fallback ItemVerbs = %v, %v", verbs, err)
	}
	if raw := w.storedVerbs("guestbook"); raw == nil || *raw != `["read","sign"]` {
		t.Fatalf("the idle fallback did not store the verbs: %v", raw)
	}

	// Now through loading a room.
	if _, err := w.store.db.Exec("UPDATE world_items SET script_verbs = NULL"); err != nil {
		t.Fatal(err)
	}
	w.join(w.alice)
	w.sync()
	if raw := w.storedVerbs("guestbook"); raw == nil || *raw != `["read","sign"]` {
		t.Fatalf("loading the room did not store the verbs: %v", raw)
	}
}

// The backfill is conditional on the stored source: a script re-saved in the
// meantime keeps the verbs its own save recorded.
func TestSetWorldItemVerbsIfSourceIsConditional(t *testing.T) {
	w := newScriptWorld(t)
	const old, newer = `verbs = { old = function() end }`, `verbs = { newer = function() end }`
	item := w.item("book", old)
	set := func(raw string) {
		t.Helper()
		if _, err := w.store.db.Exec("UPDATE world_items SET script_verbs = ?", raw); err != nil {
			t.Fatal(err)
		}
	}
	null := func() {
		t.Helper()
		if _, err := w.store.db.Exec("UPDATE world_items SET script_verbs = NULL"); err != nil {
			t.Fatal(err)
		}
	}

	// A stale source changes nothing, whatever the verbs column holds.
	null()
	if err := w.store.SetWorldItemVerbsIfSource(w.ctx, item.ID, newer, []string{"stale"}); err != nil {
		t.Fatal(err)
	}
	if raw := w.storedVerbs("book"); raw != nil {
		t.Fatalf("a stale-source backfill wrote %q", *raw)
	}
	set(`["recorded"]`)
	if err := w.store.SetWorldItemVerbsIfSource(w.ctx, item.ID, old, []string{"again"}); err != nil {
		t.Fatal(err)
	}
	if raw := w.storedVerbs("book"); raw == nil || *raw != `["recorded"]` {
		t.Fatalf("a backfill overwrote already-known verbs: %v", raw)
	}

	// The matching source with unknown verbs is filled in.
	null()
	if err := w.store.SetWorldItemVerbsIfSource(w.ctx, item.ID, old, []string{"old"}); err != nil {
		t.Fatal(err)
	}
	if raw := w.storedVerbs("book"); raw == nil || *raw != `["old"]` {
		t.Fatalf("matching backfill stored %v", raw)
	}
}
