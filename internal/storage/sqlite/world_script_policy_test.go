package sqlite

import (
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestRoomScriptPolicyDefaultsToOpenAndIsChecked(t *testing.T) {
	w := newScriptWorld(t)
	room, err := w.store.GetWorldRoomByID(w.ctx, w.room.ID)
	if err != nil || room.ScriptPolicy != service.ScriptPolicyOpen {
		t.Fatalf("a new room's policy = %q, %v; want open", room.ScriptPolicy, err)
	}
	for _, policy := range []string{service.ScriptPolicyOwner, service.ScriptPolicyOff, service.ScriptPolicyOpen} {
		if err := w.store.SetWorldRoomScriptPolicy(w.ctx, w.room.ID, policy); err != nil {
			t.Fatalf("setting %q: %v", policy, err)
		}
		if got, _ := w.store.GetWorldRoomBySlug(w.ctx, w.room.Slug); got.ScriptPolicy != policy {
			t.Fatalf("stored policy = %q, want %q", got.ScriptPolicy, policy)
		}
	}
	// The database refuses anything else, whatever the application checks.
	if err := w.store.SetWorldRoomScriptPolicy(w.ctx, w.room.ID, "everyone"); err == nil {
		t.Fatal("the store accepted an unknown policy")
	}
	if _, err := w.store.db.Exec("UPDATE world_rooms SET script_policy = 'bogus'"); err == nil {
		t.Fatal("the CHECK constraint accepted an unknown policy")
	}
	if err := w.store.SetWorldRoomScriptPolicy(w.ctx, 9999, service.ScriptPolicyOff); err != service.ErrRoomNotFound {
		t.Fatalf("policy on a missing room = %v, want ErrRoomNotFound", err)
	}
}

// End to end: under "owner" a stranger's running script stops at once and the
// owner's keeps running; switching back to "open" starts it again with its state
// intact. The database flags are never touched.
func TestOwnerPolicyStopsStrangersScriptsAndOpenRestoresThem(t *testing.T) {
	w := newScriptWorld(t)
	bobs := w.item("bobs", counterScript)
	alices := w.itemAs(w.alice, "alices", counterScript)
	w.join(w.alice)
	w.advance(2 * time.Second)
	if w.counter(bobs, "n") != 2 || w.counter(alices, "n") != 2 {
		t.Fatalf("setup: bob's=%d alice's=%d", w.counter(bobs, "n"), w.counter(alices, "n"))
	}

	if err := w.alice.SetScriptPolicy(w.ctx, w.room.ID, service.ScriptPolicyOwner); err != nil {
		t.Fatal(err)
	}
	w.sync()
	w.advance(3 * time.Second)
	if n := w.counter(bobs, "n"); n != 2 {
		t.Fatalf("bob's script kept running under owner: %d", n)
	}
	if n := w.counter(alices, "n"); n != 5 {
		t.Fatalf("alice's script = %d, want it to keep ticking (5)", n)
	}
	if on, _ := w.scriptEnabled("bobs"); !on {
		t.Fatal("the policy switched bob's script off in the database")
	}
	if !strings.Contains(w.scriptLog("bobs"), "not running: this room only runs scripts written by its owner") {
		t.Fatalf("bob's log:\n%s", w.scriptLog("bobs"))
	}
	info, _ := w.carol.ItemScript(w.ctx, w.room.ID, "bobs")
	if info.RoomPolicy != service.ScriptPolicyOwner || info.NotRunning == "" {
		t.Fatalf("script info under owner = %+v", info)
	}

	// Bob cannot turn anything on under it; nor can he edit his way back in.
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "bobs", counterScript, true); err == nil || !strings.Contains(err.Error(), "only runs scripts written by its owner") {
		t.Fatalf("bob enabling under owner = %v", err)
	}

	if err := w.alice.SetScriptPolicy(w.ctx, w.room.ID, service.ScriptPolicyOpen); err != nil {
		t.Fatal(err)
	}
	w.sync()
	w.advance(2 * time.Second)
	if n := w.counter(bobs, "n"); n != 4 {
		t.Fatalf("bob's script = %d after the policy went back to open, want it to resume from 2 (4)", n)
	}

	// "off" stops everything, the room's own script included.
	if err := w.alice.SetRoomScript(w.ctx, w.room.ID, counterScript, true); err != nil {
		t.Fatal(err)
	}
	if err := w.alice.SetScriptPolicy(w.ctx, w.room.ID, service.ScriptPolicyOff); err != nil {
		t.Fatal(err)
	}
	w.sync()
	before := w.counter(alices, "n")
	w.advance(5 * time.Second)
	if n := w.counter(alices, "n"); n != before {
		t.Fatalf("a script ran under off: %d -> %d", before, n)
	}
	if err := w.alice.SetItemScript(w.ctx, w.room.ID, "alices", counterScript, true); err == nil {
		t.Fatal("even the owner enabled a script under off")
	}
}

func TestAdminListShowsThePolicy(t *testing.T) {
	w := newScriptWorld(t)
	w.item("lamp", "x = 1")
	dave := w.addAdmin()
	if err := w.alice.SetScriptPolicy(w.ctx, w.room.ID, service.ScriptPolicyOwner); err != nil {
		t.Fatal(err)
	}
	objects, err := dave.ListScriptedObjects(w.ctx)
	if err != nil || len(objects) != 1 || objects[0].Policy != service.ScriptPolicyOwner {
		t.Fatalf("objects = %+v, %v", objects, err)
	}
	if text := strings.Join(service.FormatScriptList(objects), "\n"); !strings.Contains(text, "room policy: owner only") {
		t.Fatalf("list does not show the policy:\n%s", text)
	}
}
