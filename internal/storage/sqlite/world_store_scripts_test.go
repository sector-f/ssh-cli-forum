package sqlite

import (
	"reflect"
	"strconv"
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

// A script always has an author: saving a non-empty one without one is a
// programming mistake and is refused, for items and rooms, enabled or not. An
// empty script needs none.
func TestStoreRejectsANonEmptyScriptWithoutAnAuthor(t *testing.T) {
	f := newWorldFixture(t)
	ctx, s := f.ctx, f.s
	f.item("lamp", 2)
	for _, enabled := range []bool{true, false} {
		w := service.ScriptWrite{Source: "x = 1", Enabled: enabled}
		if err := s.SetWorldItemScript(ctx, f.room.ID, "lamp", w); err == nil {
			t.Fatalf("item script saved with author 0 (enabled %v)", enabled)
		}
		if err := s.SetWorldRoomScript(ctx, f.room.ID, w); err == nil {
			t.Fatalf("room script saved with author 0 (enabled %v)", enabled)
		}
	}
	if item := f.getItem("lamp"); item.Script != "" || item.ScriptEnabled || f.getRoom().Script != "" {
		t.Fatalf("a refused save changed the row: %+v", item)
	}
	if err := s.SetWorldItemScript(ctx, f.room.ID, "lamp", service.ScriptWrite{}); err != nil {
		t.Fatalf("clearing a script without an author = %v", err)
	}
}

// A script first saved while disabled still gets its author and time, and a later
// disable does not overwrite them.
func TestStoreFirstSaveWhileDisabledStillRecordsTheAuthor(t *testing.T) {
	f := newWorldFixture(t)
	f.item("lamp", 2)
	if err := f.s.SetWorldItemScript(f.ctx, f.room.ID, "lamp", service.ScriptWrite{Source: "x = 1", AuthorID: 3, Reason: "off"}); err != nil {
		t.Fatal(err)
	}
	item := f.getItem("lamp")
	if item.ScriptAuthorID != 3 || item.ScriptUpdatedAt.IsZero() || item.ScriptEnabled {
		t.Fatalf("after a disabled first save: %+v", item)
	}
	if err := f.s.SetWorldItemScript(f.ctx, f.room.ID, "lamp", service.ScriptWrite{Source: "x = 1", AuthorID: 1, Reason: "off again"}); err != nil {
		t.Fatal(err)
	}
	if item = f.getItem("lamp"); item.ScriptAuthorID != 3 {
		t.Fatalf("a later disable replaced the author: %+v", item)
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

// script_verbs round-trips the list a save stored; an item that never had a script,
// a script without verbs, and a disabled or blank save all read as no verbs, and
// the store always writes a JSON array for a script it saves.
func TestStoreStoredVerbsRoundTrip(t *testing.T) {
	f := newWorldFixture(t)
	s := f.s
	if item := f.item("fresh", 2); len(item.Verbs) != 0 {
		t.Fatalf("a new item has verbs: %+v", item)
	}
	book := f.scripted("book", 2, 2, "verbs = {}", "read", "sign")
	if raw := rawVerbs(f, "book"); raw == nil || *raw != `["read","sign"]` || !reflect.DeepEqual(book.Verbs, []string{"read", "sign"}) {
		t.Fatalf("saved verbs: raw %v, item %+v", raw, book)
	}
	for _, w := range []service.ScriptWrite{{Source: "verbs = {}", AuthorID: 2, Reason: "off"}, {Source: "", Enabled: true}} {
		if err := s.SetWorldItemScript(f.ctx, f.room.ID, "book", w); err != nil {
			t.Fatal(err)
		}
		if raw := rawVerbs(f, "book"); raw == nil || *raw != "[]" {
			t.Fatalf("stored verbs after %+v = %v, want []", w, raw)
		}
		if item := f.getItem("book"); len(item.Verbs) != 0 {
			t.Fatalf("item after %+v has verbs: %+v", w, item)
		}
	}
	if plain := f.scripted("plain", 2, 2, "tick = 30"); len(plain.Verbs) != 0 {
		t.Fatalf("plain = %+v", plain)
	}
	if raw := rawVerbs(f, "plain"); raw == nil || *raw != "[]" {
		t.Fatalf("a script without verbs stored %v, want []", raw)
	}
	// The store never writes anything else, so unreadable JSON is a real error.
	if _, err := f.s.db.Exec("UPDATE world_items SET script_verbs = 'not json' WHERE slug = 'plain'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetWorldItemBySlug(f.ctx, f.room.ID, "plain"); err == nil {
		t.Fatal("garbage in script_verbs was read without an error")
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
	f.s.SetWorldItemScript(f.ctx, f.room.ID, "b", service.ScriptWrite{Source: "x = 1", Reason: "off", AuthorID: 2}) // disabled: not counted

	if n, err := f.s.CountRunnableWorldItemScripts(f.ctx, f.room.ID, 0, service.ScriptPolicyOpen, 1); err != nil || n != 2 {
		t.Fatalf("room count = %d, %v; want a and c", n, err)
	}
	if n, _ := f.s.CountRunnableWorldItemScripts(f.ctx, f.room.ID, a.ID, service.ScriptPolicyOpen, 1); n != 1 {
		t.Fatalf("room count excluding a = %d, want 1", n)
	}
	if n, err := f.s.CountEnabledWorldItemScriptsByCreator(f.ctx, 2, 0); err != nil || n != 2 {
		t.Fatalf("bob's count = %d, %v; want a (workshop) and d (attic)", n, err)
	}
	if n, _ := f.s.CountEnabledWorldItemScriptsByCreator(f.ctx, 2, a.ID); n != 1 {
		t.Fatalf("bob's count excluding a = %d, want 1", n)
	}
}

// The per-room cap counts only scripts the room's policy lets run. The SQL says
// that on its own, so it is checked against the service's one definition,
// service.ScriptMayRun, for every policy, owner and author in a small table.
func TestStoreRunnableScriptCountAgreesWithScriptMayRun(t *testing.T) {
	f := newWorldFixture(t)
	authors := []int{1, 2, 3}
	for _, author := range authors {
		f.scripted("by"+strconv.Itoa(author), 2, author, "x = 1")
	}
	// Disabled and blank scripts never count, whatever the policy.
	f.scripted("quiet", 2, 1, "x = 1")
	if err := f.s.SetWorldItemScript(f.ctx, f.room.ID, "quiet", service.ScriptWrite{Source: "x = 1", AuthorID: 1, Reason: "off"}); err != nil {
		t.Fatal(err)
	}
	f.item("plain", 2)

	for _, policy := range []string{service.ScriptPolicyOpen, service.ScriptPolicyOwner, service.ScriptPolicyOff, ""} {
		for _, owner := range []int{1, 2, 3, 4} {
			want := 0
			for _, author := range authors {
				if service.ScriptMayRun(policy, owner, author) {
					want++
				}
			}
			got, err := f.s.CountRunnableWorldItemScripts(f.ctx, f.room.ID, 0, policy, owner)
			if err != nil || got != want {
				t.Errorf("policy %q owner %d: SQL counts %d (%v), ScriptMayRun says %d", policy, owner, got, err, want)
			}
		}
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
	if err := f.s.SetWorldItemScript(f.ctx, f.room.ID, "missing", service.ScriptWrite{Source: "x", Enabled: true, AuthorID: 2}); err != service.ErrItemNotFound {
		t.Fatalf("script on a missing item = %v", err)
	}
	if err := f.s.SetWorldRoomScript(f.ctx, 9999, service.ScriptWrite{Source: "x", Enabled: true, AuthorID: 2}); err != service.ErrRoomNotFound {
		t.Fatalf("script on a missing room = %v", err)
	}
}
