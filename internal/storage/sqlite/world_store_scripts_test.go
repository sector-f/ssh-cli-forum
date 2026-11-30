package sqlite

import (
	"reflect"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// Persistence rules of a script's columns: who wrote it, when, why it is off, its
// stored verbs, the source-conditional disable and the enabled-script counts.

func TestStoreWorldScriptProvenanceRoundTrip(t *testing.T) {
	f := newWorldFixture(t)
	ctx, s := f.ctx, f.s
	lamp := f.item("lamp", 2)
	if lamp.ScriptAuthorID != 0 || lamp.ScriptAuthor != "" || !lamp.ScriptUpdatedAt.IsZero() || lamp.ScriptDisabledReason != "" {
		t.Fatalf("fresh item has provenance: %+v", lamp)
	}

	// Enabling records author (2 = bob) and time.
	if err := s.SetWorldItemScript(ctx, f.room.ID, "lamp", service.ScriptWrite{Source: "x = 1", Enabled: true, AuthorID: 2}); err != nil {
		t.Fatal(err)
	}
	item := f.getItem("lamp")
	if item.ScriptAuthorID != 2 || item.ScriptAuthor != "bob" || item.ScriptUpdatedAt.IsZero() || item.ScriptDisabledReason != "" {
		t.Fatalf("after enabling: %+v", item)
	}
	saved := item.ScriptUpdatedAt

	// Disabling by someone else keeps the author and time and records the reason.
	if err := s.SetWorldItemScript(ctx, f.room.ID, "lamp", service.ScriptWrite{Source: "x = 1", AuthorID: 1, Reason: "disabled by alice"}); err != nil {
		t.Fatal(err)
	}
	item = f.getItem("lamp")
	if item.ScriptEnabled || item.ScriptAuthor != "bob" || !item.ScriptUpdatedAt.Equal(saved) || item.ScriptDisabledReason != "disabled by alice" {
		t.Fatalf("after disabling: %+v (saved at %v)", item, saved)
	}

	// Re-enabling by alice makes her the author and clears the reason.
	if err := s.SetWorldItemScript(ctx, f.room.ID, "lamp", service.ScriptWrite{Source: "x = 2", Enabled: true, AuthorID: 1}); err != nil {
		t.Fatal(err)
	}
	item = f.getItem("lamp")
	if !item.ScriptEnabled || item.ScriptAuthor != "alice" || item.ScriptDisabledReason != "" || !item.ScriptUpdatedAt.After(saved) {
		t.Fatalf("after re-enabling: %+v", item)
	}

	// The conditional disable records its reason and keeps the author.
	if changed, err := s.DisableWorldItemScript(ctx, item.ID, "x = 2", "disabled automatically: boom"); err != nil || !changed {
		t.Fatalf("DisableWorldItemScript = %v, %v", changed, err)
	}
	if item = f.getItem("lamp"); item.ScriptEnabled || item.ScriptDisabledReason != "disabled automatically: boom" || item.ScriptAuthor != "alice" {
		t.Fatalf("after DisableWorldItemScript: %+v", item)
	}

	// Rooms behave the same.
	if err := s.SetWorldRoomScript(ctx, f.room.ID, service.ScriptWrite{Source: "y = 1", Enabled: true, AuthorID: 3}); err != nil {
		t.Fatal(err)
	}
	if r := f.getRoom(); r.ScriptAuthor != "carol" || r.ScriptUpdatedAt.IsZero() || r.ScriptDisabledReason != "" {
		t.Fatalf("room after enabling: %+v", r)
	}
	if changed, err := s.DisableWorldRoomScript(ctx, f.room.ID, "y = 1", "too slow"); err != nil || !changed {
		t.Fatalf("DisableWorldRoomScript = %v, %v", changed, err)
	}
	if r := f.getRoom(); r.ScriptEnabled || r.ScriptDisabledReason != "too slow" || r.ScriptAuthor != "carol" {
		t.Fatalf("room after disabling: %+v", r)
	}
	if err := s.SetWorldRoomScript(ctx, f.room.ID, service.ScriptWrite{Source: "y = 2", Enabled: true, AuthorID: 1}); err != nil {
		t.Fatal(err)
	}
	if r := f.getRoom(); r.ScriptAuthor != "alice" || r.ScriptDisabledReason != "" {
		t.Fatalf("room after re-enabling: %+v", r)
	}
}

// Rows written before provenance existed have no author and must keep working.
func TestStoreWorldScriptsFromBeforeProvenanceReadAsUnknown(t *testing.T) {
	f := newWorldFixture(t)
	f.item("old", 2)
	if _, err := f.s.db.Exec("UPDATE world_items SET script = 'x = 1', script_enabled = 1 WHERE slug = 'old'"); err != nil {
		t.Fatal(err)
	}
	item := f.getItem("old")
	if !item.ScriptEnabled || item.Script != "x = 1" || item.ScriptAuthor != "" || item.ScriptAuthorID != 0 || !item.ScriptUpdatedAt.IsZero() || item.VerbsKnown {
		t.Fatalf("legacy item = %+v", item)
	}
}

// The source-conditional disable: a stale source or a missing object changes nothing.
func TestStoreDisableScriptIsConditionalOnSource(t *testing.T) {
	f := newWorldFixture(t)
	ctx, s := f.ctx, f.s
	const old, newer = "x = 1 -- old", "x = 2 -- newer"
	item := f.scripted("lamp", 2, 2, old)
	if err := s.SetWorldRoomScript(ctx, f.room.ID, service.ScriptWrite{Source: old, Enabled: true, AuthorID: 1}); err != nil {
		t.Fatal(err)
	}
	state := func() (itemOn, roomOn bool, itemSrc, roomSrc string) {
		i, r := f.getItem("lamp"), f.getRoom()
		return i.ScriptEnabled, r.ScriptEnabled, i.Script, r.Script
	}

	for name, call := range map[string]func() (bool, error){
		"stale item":   func() (bool, error) { return s.DisableWorldItemScript(ctx, item.ID, newer, "test") },
		"stale room":   func() (bool, error) { return s.DisableWorldRoomScript(ctx, f.room.ID, newer, "test") },
		"missing item": func() (bool, error) { return s.DisableWorldItemScript(ctx, item.ID+1000, old, "test") },
		"missing room": func() (bool, error) { return s.DisableWorldRoomScript(ctx, f.room.ID+1000, old, "test") },
	} {
		if changed, err := call(); err != nil || changed {
			t.Fatalf("%s: = %v, %v; want false, nil", name, changed, err)
		}
	}
	if i, r, is, rs := state(); !i || !r || is != old || rs != old {
		t.Fatalf("a stale or missing disable changed something: %v %v %q %q", i, r, is, rs)
	}

	if changed, err := s.DisableWorldItemScript(ctx, item.ID, old, "test"); err != nil || !changed {
		t.Fatalf("matching item disable = %v, %v", changed, err)
	}
	if changed, err := s.DisableWorldRoomScript(ctx, f.room.ID, old, "test"); err != nil || !changed {
		t.Fatalf("matching room disable = %v, %v", changed, err)
	}
	if i, r, is, rs := state(); i || r || is != old || rs != old {
		t.Fatalf("a matching disable: %v %v %q %q; want off with the source kept", i, r, is, rs)
	}
}

func rawVerbs(f *worldFixture, slug string) *string {
	f.t.Helper()
	var v *string
	if err := f.s.db.QueryRow("SELECT script_verbs FROM world_items WHERE slug = ?", slug).Scan(&v); err != nil {
		f.t.Fatal(err)
	}
	return v
}

// script_verbs: NULL means "not known", '[]' means "known to have none".
func TestStoreStoredVerbsDistinguishUnknownFromNone(t *testing.T) {
	f := newWorldFixture(t)
	s := f.s
	if item := f.item("fresh", 2); item.VerbsKnown || item.Verbs != nil || rawVerbs(f, "fresh") != nil {
		t.Fatalf("a new item's verbs are not NULL: %+v", item)
	}
	book := f.scripted("book", 2, 2, "verbs = {}", "read", "sign")
	if raw := rawVerbs(f, "book"); raw == nil || *raw != `["read","sign"]` || !book.VerbsKnown || !reflect.DeepEqual(book.Verbs, []string{"read", "sign"}) {
		t.Fatalf("saved verbs: raw %v, item %+v", raw, book)
	}
	// Disabled and blank saves store "known: none".
	for _, w := range []service.ScriptWrite{{Source: "verbs = {}", Reason: "off"}, {Source: "", Enabled: true, AuthorID: 2}} {
		if err := s.SetWorldItemScript(f.ctx, f.room.ID, "book", w); err != nil {
			t.Fatal(err)
		}
		if raw := rawVerbs(f, "book"); raw == nil || *raw != "[]" {
			t.Fatalf("stored verbs after %+v = %v, want []", w, raw)
		}
		if item := f.getItem("book"); !item.VerbsKnown || len(item.Verbs) != 0 {
			t.Fatalf("item after %+v = %+v, want known and empty", w, item)
		}
	}
	// A script without verbs is known to have none, not NULL.
	if plain := f.scripted("plain", 2, 2, "tick = 30"); !plain.VerbsKnown || len(plain.Verbs) != 0 {
		t.Fatalf("plain = %+v", plain)
	}
	// Unreadable JSON is treated as not known.
	if _, err := f.s.db.Exec("UPDATE world_items SET script_verbs = 'not json' WHERE slug = 'plain'"); err != nil {
		t.Fatal(err)
	}
	if plain := f.getItem("plain"); plain.VerbsKnown {
		t.Fatalf("garbage verbs read as known: %+v", plain)
	}
}

// The backfill is conditional on the stored source and on the verbs being unknown,
// so a re-save made meanwhile keeps the verbs its own save recorded.
func TestStoreSetWorldItemVerbsIfSourceIsConditional(t *testing.T) {
	f := newWorldFixture(t)
	const old, newer = "verbs = { old = function() end }", "verbs = { newer = function() end }"
	item := f.scripted("book", 2, 2, old)
	setRaw := func(raw any) {
		t.Helper()
		if _, err := f.s.db.Exec("UPDATE world_items SET script_verbs = ?", raw); err != nil {
			t.Fatal(err)
		}
	}

	setRaw(nil)
	if err := f.s.SetWorldItemVerbsIfSource(f.ctx, item.ID, newer, []string{"stale"}); err != nil {
		t.Fatal(err)
	}
	if raw := rawVerbs(f, "book"); raw != nil {
		t.Fatalf("a stale-source backfill wrote %q", *raw)
	}
	setRaw(`["recorded"]`)
	if err := f.s.SetWorldItemVerbsIfSource(f.ctx, item.ID, old, []string{"again"}); err != nil {
		t.Fatal(err)
	}
	if raw := rawVerbs(f, "book"); raw == nil || *raw != `["recorded"]` {
		t.Fatalf("a backfill overwrote known verbs: %v", raw)
	}
	setRaw(nil)
	if err := f.s.SetWorldItemVerbsIfSource(f.ctx, item.ID, old, []string{"old"}); err != nil {
		t.Fatal(err)
	}
	if raw := rawVerbs(f, "book"); raw == nil || *raw != `["old"]` {
		t.Fatalf("matching backfill stored %v", raw)
	}
}

func TestStoreEnabledScriptCounts(t *testing.T) {
	f := newWorldFixture(t)
	if err := f.s.CreateWorldRoom(f.ctx, "attic", "Attic", "", 1); err != nil {
		t.Fatal(err)
	}
	attic, _ := f.s.GetWorldRoomBySlug(f.ctx, "attic")
	a := f.scripted("a", 2, 2, "x = 1")
	f.scripted("b", 2, 2, "x = 1")
	f.scripted("c", 3, 3, "x = 1")
	f.item("plain", 2)
	if err := f.s.CreateWorldItem(f.ctx, attic.ID, 2, "d", "d", "A thing."); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetWorldItemScript(f.ctx, attic.ID, "d", service.ScriptWrite{Source: "x = 1", Enabled: true, AuthorID: 2}); err != nil {
		t.Fatal(err)
	}
	f.s.SetWorldItemScript(f.ctx, f.room.ID, "b", service.ScriptWrite{Source: "x = 1", Reason: "off"}) // disabled: not counted

	if n, err := f.s.CountEnabledWorldItemScripts(f.ctx, f.room.ID, 0); err != nil || n != 2 {
		t.Fatalf("room count = %d, %v; want a and c", n, err)
	}
	if n, _ := f.s.CountEnabledWorldItemScripts(f.ctx, f.room.ID, a.ID); n != 1 {
		t.Fatalf("room count excluding a = %d, want 1", n)
	}
	if n, err := f.s.CountEnabledWorldItemScriptsByCreator(f.ctx, 2, 0); err != nil || n != 2 {
		t.Fatalf("bob's count = %d, %v; want a (workshop) and d (attic)", n, err)
	}
	if n, _ := f.s.CountEnabledWorldItemScriptsByCreator(f.ctx, 2, a.ID); n != 1 {
		t.Fatalf("bob's count excluding a = %d, want 1", n)
	}
}

func TestStoreRoomScriptPolicyDefaultsToOpenAndIsChecked(t *testing.T) {
	f := newWorldFixture(t)
	if room := f.getRoom(); room.ScriptPolicy != service.ScriptPolicyOpen {
		t.Fatalf("a new room's policy = %q, want open", room.ScriptPolicy)
	}
	for _, policy := range []string{service.ScriptPolicyOwner, service.ScriptPolicyOff, service.ScriptPolicyOpen} {
		if err := f.s.SetWorldRoomScriptPolicy(f.ctx, f.room.ID, policy); err != nil {
			t.Fatalf("setting %q: %v", policy, err)
		}
		if got, _ := f.s.GetWorldRoomBySlug(f.ctx, f.room.Slug); got.ScriptPolicy != policy {
			t.Fatalf("stored policy = %q, want %q", got.ScriptPolicy, policy)
		}
	}
	if err := f.s.SetWorldRoomScriptPolicy(f.ctx, f.room.ID, "everyone"); err == nil {
		t.Fatal("the store accepted an unknown policy")
	}
	if _, err := f.s.db.Exec("UPDATE world_rooms SET script_policy = 'bogus'"); err == nil {
		t.Fatal("the CHECK constraint accepted an unknown policy")
	}
	if err := f.s.SetWorldRoomScriptPolicy(f.ctx, 9999, service.ScriptPolicyOff); err != service.ErrRoomNotFound {
		t.Fatalf("policy on a missing room = %v, want ErrRoomNotFound", err)
	}
}

func TestStoreSetScriptOnAMissingObject(t *testing.T) {
	f := newWorldFixture(t)
	if err := f.s.SetWorldItemScript(f.ctx, f.room.ID, "missing", service.ScriptWrite{Source: "x", Enabled: true}); err != service.ErrItemNotFound {
		t.Fatalf("script on a missing item = %v", err)
	}
	if err := f.s.SetWorldRoomScript(f.ctx, 9999, service.ScriptWrite{Source: "x", Enabled: true}); err != service.ErrRoomNotFound {
		t.Fatalf("script on a missing room = %v", err)
	}
}
