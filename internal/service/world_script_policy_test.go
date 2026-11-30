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

// policyKit has a room owned by alice and three scripted items: by alice, by bob,
// and by carol.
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
	}{{"alices", kitAlice}, {"bobs", kitBob}, {"carols", kitCarol}} {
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
	if got := loadedNames(k); got != "alices,bobs,carols" {
		t.Fatalf("loaded = %q", got)
	}
}

func TestOwnerPolicyRunsOnlyScriptsLastEditedByTheOwner(t *testing.T) {
	k, srcs := policyKit(t, ScriptPolicyOwner)
	k.join(polRoom, "alice")
	if got := loadedNames(k); got != "alices" {
		t.Fatalf("loaded = %q, want only alice's", got)
	}
	for _, name := range []string{"bobs", "carols"} {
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
	for id := 10; id <= 12; id++ {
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
	if got := loadedNames(k); got != "alices,bobs,carols" {
		t.Fatalf("loaded = %q", got)
	}
	for _, step := range []struct{ policy, want string }{
		{ScriptPolicyOwner, "alices"},
		{ScriptPolicyOff, ""},
		{ScriptPolicyOwner, "alices"},
		{ScriptPolicyOpen, "alices,bobs,carols"},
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

// Slots held by scripts the policy keeps quiet do not count against the room's
// cap: strangers fill it under "open", the owner switches to "owner" and can then
// add their own, and switching back counts everything again.
func TestScriptsThePolicyKeepsQuietDoNotHoldRoomSlots(t *testing.T) {
	ctx := context.Background()
	k := newKit(t, func(c *WorldScriptConfig) { c.MaxScriptedItemsPerRoom, c.MaxScriptedItemsPerMember = 3, 10 })
	k.store.addRoom(polRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{})
	for i, name := range []string{"c1", "c2", "c3"} {
		k.store.addItem(polRoom, 10+i, name, kitCarol, "")
	}
	k.store.addItem(polRoom, 20, "mine", kitAlice, "")
	k.store.addItem(polRoom, 21, "mine-too", kitAlice, "")
	alice, carol := k.sessionFor(kitAlice), k.sessionFor(kitCarol)
	save := func(s *WorldSession, name string) error {
		return k.await(func() error { return s.SetItemScript(ctx, polRoom, name, src, true) })
	}
	for _, name := range []string{"c1", "c2", "c3"} {
		if err := save(carol, name); err != nil {
			t.Fatalf("carol enabling %s under open: %v", name, err)
		}
	}
	if err := save(alice, "mine"); !errors.Is(err, ErrTooManyScripts) {
		t.Fatalf("the owner under open with the room full = %v, want ErrTooManyScripts", err)
	}

	if err := alice.SetScriptPolicy(ctx, polRoom, ScriptPolicyOwner); err != nil {
		t.Fatal(err)
	}
	k.pump()
	if err := save(alice, "mine"); err != nil {
		t.Fatalf("the owner under owner policy, with strangers' scripts quiet = %v", err)
	}
	for _, id := range []int{10, 11, 12} {
		if !k.store.item(id).ScriptEnabled {
			t.Fatalf("item %d was switched off in the database by the policy", id)
		}
	}

	// Back to open everything counts again: 3 + 1 > 3, so nothing more fits.
	if err := alice.SetScriptPolicy(ctx, polRoom, ScriptPolicyOpen); err != nil {
		t.Fatal(err)
	}
	k.pump()
	if err := save(alice, "mine-too"); !errors.Is(err, ErrTooManyScripts) {
		t.Fatalf("a second owner script after switching back to open = %v, want ErrTooManyScripts", err)
	}
}

// What a member sees of a scripted item follows whether its script runs: under
// "owner" only the owner's scripts are active, under "off" and while scripting is
// off server-wide none, and an item that is quiet offers no verbs and cannot be used.
func TestQuietScriptsAreNotActiveAndOfferNothing(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name       string
		policy     string
		globalOff  bool
		wantActive map[string]bool
	}{
		{"open", ScriptPolicyOpen, false, map[string]bool{"alices": true, "bobs": true}},
		{"owner", ScriptPolicyOwner, false, map[string]bool{"alices": true, "bobs": false}},
		{"off", ScriptPolicyOff, false, map[string]bool{"alices": false, "bobs": false}},
		{"scripting off server-wide", ScriptPolicyOpen, true, map[string]bool{"alices": false, "bobs": false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, _ := policyKit(t, tc.policy)
			for _, id := range []int{10, 11} {
				k.store.item(id).Verbs = []string{"poke"}
			}
			if tc.globalOff {
				k.store.setControl(false, 0)
				k.rt.pollControl()
			}
			carol, _ := k.joinSession(polRoom, kitCarol)
			items, err := carol.ListItems(ctx, polRoom)
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range items {
				want, listed := tc.wantActive[it.Slug]
				if !listed {
					continue
				}
				if !it.ScriptEnabled || it.ScriptActive != want {
					t.Errorf("ListItems %s: enabled %v active %v, want active %v", it.Slug, it.ScriptEnabled, it.ScriptActive, want)
				}
				got, err := carol.GetItemBySlug(ctx, polRoom, it.Slug)
				if err != nil || got.ScriptActive != want {
					t.Errorf("GetItemBySlug %s: active %v (%v), want %v", it.Slug, got.ScriptActive, err, want)
				}
				examined, err := carol.ExamineItem(ctx, polRoom, it.Slug)
				if err != nil || examined.ScriptActive != want {
					t.Errorf("ExamineItem %s: active %v (%v), want %v", it.Slug, examined.ScriptActive, err, want)
				}
				verbs, err := carol.ItemVerbs(ctx, polRoom, it.Slug)
				if err != nil || (len(verbs) > 0) != want {
					t.Errorf("ItemVerbs %s = %v (%v), want offered %v", it.Slug, verbs, err, want)
				}
				info, err := carol.ItemScript(ctx, polRoom, it.Slug)
				if err != nil || (info.NotRunning != "") == want {
					t.Errorf("ItemScript %s: NotRunning %q (%v), want a reason exactly when quiet", it.Slug, info.NotRunning, err)
				}
				err = carol.UseItem(ctx, polRoom, it.Slug, "poke", nil)
				switch {
				case want && err != nil:
					t.Errorf("UseItem %s = %v, want nil", it.Slug, err)
				case !want && tc.globalOff && !errors.Is(err, ErrScriptingDisabled):
					t.Errorf("UseItem %s while scripting is off = %v, want ErrScriptingDisabled", it.Slug, err)
				case !want && !tc.globalOff && !errors.Is(err, ErrItemNotScripted):
					t.Errorf("UseItem %s of a quiet script = %v, want ErrItemNotScripted", it.Slug, err)
				}
			}
		})
	}
}

// ScriptInfo tells a reader the policy and, if it applies, why a script is quiet.
func TestScriptInfoReportsThePolicy(t *testing.T) {
	k, _ := policyKit(t, ScriptPolicyOwner)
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
