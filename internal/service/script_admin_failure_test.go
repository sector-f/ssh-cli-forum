package service

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// An administrator's action that fails part of the way must still take effect for
// what was done: the epoch is bumped on every path after state was written, the
// rest of the work is still attempted, and the partial result comes back with the
// error. These tests inject store failures into the shared kit's fake store.

var errInjected = errors.New("database is locked")

// banKit is the session kit with three enabled scripts last edited by bob:
// workshop/clock, workshop/flag and workshop/lamp, in the order a ban switches
// them off. The room's own script is removed so that only bob's remain.
func banKit(t *testing.T) (*kit, *ScriptAdmin, string) {
	t.Helper()
	k, src := sessionKit(t)
	k.store.setRoomScript(sesRoom, "", false)
	k.store.addItem(sesRoom, 11, "clock", kitBob, src)
	k.store.addItem(sesRoom, 12, "flag", kitBob, src)
	return k, NewScriptAdmin(k.store), src
}

func enabledCount(k *kit, ids ...int) (n int) {
	for _, id := range ids {
		if k.store.item(id).ScriptEnabled {
			n++
		}
	}
	return n
}

func TestBanWithAFailingDisableStillSwitchesOffTheRestAndBumpsTheEpoch(t *testing.T) {
	k, admin, _ := banKit(t)
	ctx := context.Background()
	epoch := k.store.epoch
	k.store.failNth("ForceDisableWorldItemScript", 2, errInjected)

	disabled, notices, err := admin.Ban(ctx, kitDave, "bob", "spam")
	if !errors.Is(err, errInjected) || !strings.Contains(err.Error(), "workshop/flag") {
		t.Fatalf("Ban error = %v, want the injected failure naming workshop/flag", err)
	}
	if got := strings.Join(disabled, ","); got != "workshop/clock,workshop/lamp" {
		t.Fatalf("partial list = %q, want the two that were switched off", got)
	}
	if k.store.item(11).ScriptEnabled || k.store.item(10).ScriptEnabled || !k.store.item(12).ScriptEnabled {
		t.Fatal("the failure stopped the other scripts from being switched off, or switched off the wrong one")
	}
	if k.store.epoch != epoch+1 {
		t.Fatalf("epoch %d -> %d: the running service was not told", epoch, k.store.epoch)
	}
	if len(notices) != 1 || !strings.Contains(notices[0].Text, "workshop/clock, workshop/lamp") || strings.Contains(notices[0].Text, "flag") {
		t.Fatalf("notices = %+v, want one listing exactly what was switched off", notices)
	}

	// Banning again finishes the job, without announcing the others a second time.
	disabled, notices, err = admin.Ban(ctx, kitDave, "bob", "spam")
	if err != nil || strings.Join(disabled, ",") != "workshop/flag" {
		t.Fatalf("retry = %v, %v", disabled, err)
	}
	if k.store.epoch != epoch+2 || enabledCount(k, 10, 11, 12) != 0 {
		t.Fatalf("after the retry: epoch %d, %d scripts still on", k.store.epoch, enabledCount(k, 10, 11, 12))
	}
	if len(notices) != 1 || strings.Contains(notices[0].Text, "clock") || strings.Contains(notices[0].Text, "lamp") || !strings.Contains(notices[0].Text, "workshop/flag") {
		t.Fatalf("retry notice = %+v, want only the newly switched-off script", notices)
	}
	if all, _ := k.store.noticesFor(kitBob); len(all) != 2 {
		t.Fatalf("bob has %d notices, want 2", len(all))
	}
	// A third run has nothing left to do and says nothing more.
	if disabled, notices, err = admin.Ban(ctx, kitDave, "bob", "spam"); err != nil || len(disabled) != 0 || len(notices) != 0 {
		t.Fatalf("a third ban = %v, %v, %v", disabled, notices, err)
	}
	if all, _ := k.store.noticesFor(kitBob); len(all) != 2 {
		t.Fatalf("a no-op ban stored another notice: %d", len(all))
	}
}

// The error of a failing bump is reported with, not instead of, the original one.
func TestBanReportsBothTheDisableAndTheEpochFailure(t *testing.T) {
	k, admin, _ := banKit(t)
	errBump := errors.New("epoch table is gone")
	k.store.failNth("ForceDisableWorldItemScript", 1, errInjected)
	k.store.failNth("BumpWorldScriptEpoch", 1, errBump)
	disabled, _, err := admin.Ban(context.Background(), kitDave, "bob", "")
	if !errors.Is(err, errInjected) || !errors.Is(err, errBump) {
		t.Fatalf("error = %v, want both failures", err)
	}
	if len(disabled) != 2 {
		t.Fatalf("disabled = %v, want the two that did not fail", disabled)
	}
}

// The epoch is bumped even when listing the member's scripts fails, because the ban
// itself was written; and it is not bumped when nothing was written at all.
func TestBanBumpsOnlyWhenSomethingWasWritten(t *testing.T) {
	k, admin, _ := banKit(t)
	ctx := context.Background()
	epoch := k.store.epoch

	k.store.failNth("AddWorldScriptBan", 1, errInjected)
	if _, _, err := admin.Ban(ctx, kitDave, "bob", ""); !errors.Is(err, errInjected) {
		t.Fatalf("Ban = %v", err)
	}
	if k.store.epoch != epoch || enabledCount(k, 10, 11, 12) != 3 {
		t.Fatalf("a failed ban write changed something: epoch %d, %d on", k.store.epoch, enabledCount(k, 10, 11, 12))
	}

	k.store.failNth("ListEnabledWorldScriptsByAuthor", 1, errInjected)
	if _, _, err := admin.Ban(ctx, kitDave, "bob", ""); !errors.Is(err, errInjected) {
		t.Fatalf("Ban = %v", err)
	}
	if k.store.epoch != epoch+1 {
		t.Fatalf("the ban was written but the epoch was not bumped (%d)", k.store.epoch)
	}
	if _, banned, _ := k.store.GetWorldScriptBan(ctx, kitBob); !banned {
		t.Fatal("the ban was not written")
	}
}

func TestDisableFailures(t *testing.T) {
	k, admin, _ := banKit(t)
	ctx := context.Background()
	epoch := k.store.epoch

	// Nothing written: nothing to announce, and a retry works.
	k.store.failNth("ForceDisableWorldItemScript", 1, errInjected)
	if changed, _, err := admin.Disable(ctx, "workshop/lamp", "x"); !errors.Is(err, errInjected) || changed {
		t.Fatalf("Disable = %v, %v", changed, err)
	}
	if !k.store.item(10).ScriptEnabled || k.store.epoch != epoch {
		t.Fatal("a failed disable changed something")
	}

	// The script goes off but the notice cannot be stored: still bumped, still reported.
	k.store.failNth("AddWorldScriptNotice", 1, errInjected)
	changed, notices, err := admin.Disable(ctx, "workshop/lamp", "x")
	if !errors.Is(err, errInjected) || !changed || len(notices) != 0 {
		t.Fatalf("Disable = %v, %v, %v", changed, notices, err)
	}
	if k.store.item(10).ScriptEnabled || k.store.epoch != epoch+1 {
		t.Fatalf("lamp on %v, epoch %d: the running service was not told", k.store.item(10).ScriptEnabled, k.store.epoch)
	}

	// Both the notice and the bump fail: both are reported.
	errBump := errors.New("epoch table is gone")
	k.store.failNth("AddWorldScriptNotice", 1, errInjected)
	k.store.failNth("BumpWorldScriptEpoch", 1, errBump)
	if _, _, err := admin.Disable(ctx, "workshop/clock", ""); !errors.Is(err, errInjected) || !errors.Is(err, errBump) {
		t.Fatalf("Disable = %v, want both failures", err)
	}
}

func TestSetEnabledFailures(t *testing.T) {
	k, admin, _ := banKit(t)
	ctx := context.Background()
	epoch := k.store.epoch

	k.store.failNth("SetWorldScriptingEnabled", 1, errInjected)
	if err := admin.SetEnabled(ctx, false); !errors.Is(err, errInjected) {
		t.Fatalf("SetEnabled = %v", err)
	}
	if k.store.scriptingOff || k.store.epoch != epoch {
		t.Fatal("a failed switch changed something")
	}

	// The switch is written, the bump fails: the error says so, a retry fixes the epoch.
	k.store.failNth("BumpWorldScriptEpoch", 1, errInjected)
	if err := admin.SetEnabled(ctx, false); !errors.Is(err, errInjected) {
		t.Fatalf("SetEnabled = %v", err)
	}
	if !k.store.scriptingOff || k.store.epoch != epoch {
		t.Fatalf("off %v epoch %d", k.store.scriptingOff, k.store.epoch)
	}
	if err := admin.SetEnabled(ctx, false); err != nil || k.store.epoch != epoch+1 {
		t.Fatalf("retry = %v, epoch %d", err, k.store.epoch)
	}
}

// Unban writes only the ban row, which is read from the database whenever a member
// tries to enable a script, so no running room depends on it and it bumps nothing.
func TestUnbanFailureLeavesTheBanAndNeedsNoEpoch(t *testing.T) {
	k, admin, _ := banKit(t)
	ctx := context.Background()
	if _, _, err := admin.Ban(ctx, kitDave, "bob", "spam"); err != nil {
		t.Fatal(err)
	}
	epoch := k.store.epoch
	k.store.failNth("RemoveWorldScriptBan", 1, errInjected)
	if was, err := admin.Unban(ctx, "bob"); !errors.Is(err, errInjected) || was {
		t.Fatalf("Unban = %v, %v", was, err)
	}
	if _, banned, _ := k.store.GetWorldScriptBan(ctx, kitBob); !banned {
		t.Fatal("a failed unban lifted the ban")
	}
	if was, err := admin.Unban(ctx, "bob"); err != nil || !was {
		t.Fatalf("retry = %v, %v", was, err)
	}
	if k.store.epoch != epoch {
		t.Fatalf("unban bumped the epoch (%d -> %d)", epoch, k.store.epoch)
	}
}

// Through a session, a ban that fails part of the way still stops the scripts it
// did switch off in the running server, and the member's connected sessions are told.
func TestSessionBanThatFailsHalfwayStillStopsTheSwitchedOffScripts(t *testing.T) {
	k, _, _ := banKit(t)
	ctx := context.Background()
	k.join(sesRoom, "alice") // loads the room: clock, flag and lamp run
	if k.objects(sesRoom) != 3 {
		t.Fatalf("%d scripts loaded, want 3", k.objects(sesRoom))
	}
	k.store.failNth("ForceDisableWorldItemScript", 2, errInjected)
	disabled, err := k.sessionFor(kitDave).BanScripter(ctx, "bob", "spam")
	if !errors.Is(err, errInjected) || len(disabled) != 2 {
		t.Fatalf("BanScripter = %v, %v", disabled, err)
	}
	k.pump()
	if got := k.objects(sesRoom); got != 1 {
		t.Fatalf("%d scripts still run after the partial ban, want only the one that could not be switched off", got)
	}
}
