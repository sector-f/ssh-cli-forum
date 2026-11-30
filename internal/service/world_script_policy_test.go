package service

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// A room's script policy: open (anyone's scripts run), owner (only scripts whose
// last editor is the room's owner) and off (none).

const polRoom = 1

// policyKit has a room owned by alice and four scripted items: by alice, by bob,
// by carol, and one saved before authors were recorded.
func policyKit(t *testing.T, policy string) (*kit, map[string]string) {
	t.Helper()
	k := newKit(t)
	k.store.addRoom(polRoom, "Workshop", kitAlice)
	r := k.store.rooms[polRoom]
	r.ScriptPolicy = policy
	k.store.rooms[polRoom] = r
	srcs := map[string]string{}
	for i, who := range []struct {
		name   string
		author int
	}{{"alices", kitAlice}, {"bobs", kitBob}, {"carols", kitCarol}, {"legacy", 0}} {
		src := k.script(&fakeScript{})
		srcs[who.name] = src
		k.store.addItem(polRoom, 10+i, who.name, kitBob, src)
		k.store.item(10 + i).ScriptAuthorID = who.author
	}
	return k, srcs
}

func loadedNames(k *kit) string {
	var names []string
	for _, obj := range k.rt.rooms[polRoom] {
		names = append(names, obj.name)
	}
	return strings.Join(names, ",")
}

func TestOpenPolicyRunsEveryonesScripts(t *testing.T) {
	k, _ := policyKit(t, ScriptPolicyOpen)
	k.join(polRoom, "alice")
	if got := loadedNames(k); got != "alices,bobs,carols,legacy" {
		t.Fatalf("loaded = %q", got)
	}
}

func TestOwnerPolicyRunsOnlyScriptsLastEditedByTheOwner(t *testing.T) {
	k, srcs := policyKit(t, ScriptPolicyOwner)
	k.join(polRoom, "alice")
	if got := loadedNames(k); got != "alices" {
		t.Fatalf("loaded = %q, want only alice's", got)
	}
	for _, name := range []string{"bobs", "carols", "legacy"} {
		if len(k.enginesOf(srcs[name])) != 0 {
			t.Errorf("%s's script was compiled although the room only runs its owner's", name)
		}
	}
	log := k.logOf(WorldOwnerItem, 11)
	if !strings.Contains(log, "not running: this room only runs scripts written by its owner") {
		t.Fatalf("bob's log does not say why it is quiet:\n%s", log)
	}
	if strings.Contains(k.logOf(WorldOwnerItem, 10), "not running") {
		t.Fatal("the owner's own script was told it is not running")
	}
	// Nothing in the database was touched.
	for id := 10; id <= 13; id++ {
		if !k.store.item(id).ScriptEnabled {
			t.Errorf("item %d was switched off in the database by the policy", id)
		}
	}
}

func TestOffPolicyRunsNothingEvenTheRoomsOwnScript(t *testing.T) {
	k, _ := policyKit(t, ScriptPolicyOff)
	roomSrc := k.script(&fakeScript{})
	k.store.setRoomScript(polRoom, roomSrc, true)
	r := k.store.rooms[polRoom]
	r.ScriptAuthorID = kitAlice
	k.store.rooms[polRoom] = r
	k.join(polRoom, "alice")
	if got := loadedNames(k); got != "" || len(k.engines) != 0 {
		t.Fatalf("loaded %q, %d engines under policy off", got, len(k.engines))
	}
	if !strings.Contains(k.logOf(WorldOwnerRoom, polRoom), "not running: scripts are switched off in this room") {
		t.Fatalf("room script log:\n%s", k.logOf(WorldOwnerRoom, polRoom))
	}
}

// The room's own script follows the same rule as items under "owner".
func TestOwnerPolicyAppliesToTheRoomScriptToo(t *testing.T) {
	k := newKit(t)
	k.store.addRoom(polRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{})
	k.store.setRoomScript(polRoom, src, true)
	setPolicy := func(policy string, author int) {
		r := k.store.rooms[polRoom]
		r.ScriptPolicy, r.ScriptAuthorID = policy, author
		k.store.rooms[polRoom] = r
	}
	setPolicy(ScriptPolicyOwner, kitAlice)
	k.join(polRoom, "alice")
	if loadedNames(k) != "Workshop" {
		t.Fatalf("the owner's room script did not run under owner: %q", loadedNames(k))
	}
	// An administrator (not the owner) was its last editor.
	setPolicy(ScriptPolicyOwner, kitDave)
	k.rt.reload(polRoom)
	if loadedNames(k) != "" {
		t.Fatalf("a room script last edited by someone else ran under owner: %q", loadedNames(k))
	}
}

// Changing the policy reloads the room, and switching back restores everything.
func TestChangingThePolicyReloadsTheRoomAndSwitchingBackRestoresScripts(t *testing.T) {
	k, _ := policyKit(t, ScriptPolicyOpen)
	alice, _ := k.joinSession(polRoom, kitAlice)
	ctx := context.Background()
	if got := loadedNames(k); got != "alices,bobs,carols,legacy" {
		t.Fatalf("loaded = %q", got)
	}
	for _, step := range []struct{ policy, want string }{
		{ScriptPolicyOwner, "alices"},
		{ScriptPolicyOff, ""},
		{ScriptPolicyOwner, "alices"},
		{ScriptPolicyOpen, "alices,bobs,carols,legacy"},
	} {
		if err := alice.SetScriptPolicy(ctx, polRoom, step.policy); err != nil {
			t.Fatal(err)
		}
		k.pump()
		if got := loadedNames(k); got != step.want {
			t.Fatalf("after %q: loaded = %q, want %q", step.policy, got, step.want)
		}
		if k.store.rooms[polRoom].ScriptPolicy != step.policy {
			t.Fatalf("stored policy = %q", k.store.rooms[polRoom].ScriptPolicy)
		}
	}
}

func TestOnlyTheOwnerOrAnAdminChangesThePolicy(t *testing.T) {
	k, _ := policyKit(t, ScriptPolicyOpen)
	ctx := context.Background()
	for name, id := range map[string]int{"creator": kitBob, "stranger": kitCarol} {
		if err := k.sessionFor(id).SetScriptPolicy(ctx, polRoom, ScriptPolicyOff); err != ErrPermissionDenied {
			t.Errorf("%s SetScriptPolicy = %v, want permission denied", name, err)
		}
	}
	if k.store.rooms[polRoom].ScriptPolicy != ScriptPolicyOpen {
		t.Fatal("a refused call changed the policy")
	}
	if err := k.sessionFor(kitDave).SetScriptPolicy(ctx, polRoom, ScriptPolicyOwner); err != nil {
		t.Fatalf("admin SetScriptPolicy = %v", err)
	}
	if err := k.sessionFor(kitAlice).SetScriptPolicy(ctx, polRoom, "everyone"); !errors.Is(err, ErrScriptPolicyInvalid) {
		t.Fatalf("an unknown policy = %v, want ErrScriptPolicyInvalid", err)
	}
}

// At save and enable time the policy decides who may turn a script on; anybody
// may still turn their own off.
func TestPolicyIsEnforcedWhenEnablingScripts(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		policy   string
		wantWhy  string
		bobOK    bool
		aliceOK  bool
		daveOK   bool
		roomOnly bool
	}{
		{ScriptPolicyOpen, "", true, true, true, false},
		{ScriptPolicyOwner, "only runs scripts written by its owner", false, true, false, false},
		{ScriptPolicyOff, "switched off in this room", false, false, false, false},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			k, srcs := policyKit(t, tc.policy)
			fresh := k.script(&fakeScript{})
			for name, c := range map[string]struct {
				s  *WorldSession
				ok bool
			}{"creator bob": {k.sessionFor(kitBob), tc.bobOK}, "owner alice": {k.sessionFor(kitAlice), tc.aliceOK}, "admin dave": {k.sessionFor(kitDave), tc.daveOK}} {
				var err error
				if e := k.await(func() error { return c.s.SetItemScript(ctx, polRoom, "bobs", fresh, true) }); e != nil {
					err = e
				}
				if c.ok && err != nil {
					t.Errorf("%s enabling under %s = %v, want ok", name, tc.policy, err)
				}
				if !c.ok {
					if !errors.Is(err, ErrScriptsRestricted) || !strings.Contains(err.Error(), tc.wantWhy) {
						t.Errorf("%s enabling under %s = %v, want ErrScriptsRestricted mentioning %q", name, tc.policy, err, tc.wantWhy)
					}
				}
			}
			// Turning a script off is always allowed.
			if err := k.sessionFor(kitBob).SetItemScript(ctx, polRoom, "bobs", srcs["bobs"], false); err != nil {
				t.Errorf("disabling under %s = %v", tc.policy, err)
			}
			// The room's own script follows the same rule.
			err := k.await(func() error { return k.sessionFor(kitAlice).SetRoomScript(ctx, polRoom, fresh, true) })
			if tc.aliceOK != (err == nil) {
				t.Errorf("owner enabling the room script under %s = %v", tc.policy, err)
			}
		})
	}
}

// Slot squatting: under "open" a stranger can fill the room's scripted-item cap;
// under "owner" or "off" they cannot start.
func TestAStrangerCannotSquatOnScriptSlotsUnderOwnerOrOff(t *testing.T) {
	ctx := context.Background()
	for _, policy := range []string{ScriptPolicyOpen, ScriptPolicyOwner, ScriptPolicyOff} {
		t.Run(policy, func(t *testing.T) {
			k := newKit(t, func(c *WorldScriptConfig) { c.MaxScriptedItemsPerRoom = 2 })
			k.store.addRoom(polRoom, "Workshop", kitAlice)
			r := k.store.rooms[polRoom]
			r.ScriptPolicy = policy
			k.store.rooms[polRoom] = r
			src := k.script(&fakeScript{})
			for i, name := range []string{"one", "two", "three"} {
				k.store.addItem(polRoom, 10+i, name, kitCarol, "")
			}
			carol := k.sessionFor(kitCarol)
			var enabled int
			for _, name := range []string{"one", "two", "three"} {
				if err := k.await(func() error { return carol.SetItemScript(ctx, polRoom, name, src, true) }); err == nil {
					enabled++
				}
			}
			switch policy {
			case ScriptPolicyOpen:
				if enabled != 2 {
					t.Fatalf("carol enabled %d scripts under open, want the cap of 2", enabled)
				}
			default:
				if enabled != 0 {
					t.Fatalf("carol enabled %d scripts under %s, want none", enabled, policy)
				}
			}
		})
	}
}

// ScriptInfo tells a reader the policy and, if it applies, why a script is quiet.
func TestScriptInfoReportsThePolicy(t *testing.T) {
	k, _ := policyKit(t, ScriptPolicyOwner)
	for i := range 4 {
		k.store.item(10 + i).VerbsKnown = true
	}
	carol := k.sessionFor(kitCarol)
	ctx := context.Background()
	info, err := carol.ItemScript(ctx, polRoom, "bobs")
	if err != nil || info.RoomPolicy != ScriptPolicyOwner || !strings.Contains(info.NotRunning, "only runs scripts written by its owner") {
		t.Fatalf("bob's script info = %+v, %v", info, err)
	}
	info, err = carol.ItemScript(ctx, polRoom, "alices")
	if err != nil || info.RoomPolicy != ScriptPolicyOwner || info.NotRunning != "" {
		t.Fatalf("the owner's script info = %+v, %v", info, err)
	}
	// A disabled script is not "not running because of the policy".
	k.store.item(11).ScriptEnabled = false
	if info, _ := carol.ItemScript(ctx, polRoom, "bobs"); info.NotRunning != "" {
		t.Fatalf("a disabled script reports %q", info.NotRunning)
	}
}
