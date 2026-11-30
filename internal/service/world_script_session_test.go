package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// Session-level behaviour (who may do what, what an administrator can do), driven
// on the kit's fake store: no SQL and no Lua, so it is instant and exact.

const sesRoom = 1

// sessionKit has a room owned by alice, bob's scripted lamp and a script on the
// room itself written by alice. dave is an administrator, carol a stranger.
func sessionKit(t *testing.T) (*kit, string) {
	t.Helper()
	k := newKit(t)
	k.store.addRoom(sesRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{verbs: []string{"sign"}})
	k.store.addItem(sesRoom, 10, "lamp", kitBob, src)
	it := k.store.item(10)
	it.ScriptAuthorID, it.Verbs, it.VerbsKnown = kitBob, []string{"sign"}, true
	k.store.setRoomScript(sesRoom, src, true)
	r := k.store.rooms[sesRoom]
	r.ScriptAuthorID = kitAlice
	k.store.rooms[sesRoom] = r
	k.rt.pollControl() // what the run loop does when it starts: record the epoch
	return k, src
}

// Anyone can read any script; only the creator, the room's owner and administrators
// can change it or read its log.
func TestStrangersReadButCannotChangeScriptsOrReadLogs(t *testing.T) {
	k, src := sessionKit(t)
	ctx := context.Background()
	carol := k.sessionFor(kitCarol)

	info, err := carol.ItemScript(ctx, sesRoom, "lamp")
	if err != nil || info.Source != src || !info.Enabled || info.CanEdit || info.Author != "" && info.AuthorID != kitBob {
		t.Fatalf("stranger ItemScript = %+v, %v", info, err)
	}
	if rinfo, err := carol.RoomScript(ctx, sesRoom); err != nil || rinfo.Source != src || rinfo.CanEdit {
		t.Fatalf("stranger RoomScript = %+v, %v", rinfo, err)
	}
	for _, enabled := range []bool{true, false} {
		if err := carol.SetItemScript(ctx, sesRoom, "lamp", "x = 1", enabled); err != ErrPermissionDenied {
			t.Errorf("stranger SetItemScript(%v) = %v", enabled, err)
		}
		if err := carol.SetRoomScript(ctx, sesRoom, "x = 1", enabled); err != ErrPermissionDenied {
			t.Errorf("stranger SetRoomScript(%v) = %v", enabled, err)
		}
	}
	if _, err := carol.ItemScriptLog(ctx, sesRoom, "lamp"); err != ErrPermissionDenied {
		t.Errorf("stranger ItemScriptLog = %v", err)
	}
	if _, err := carol.RoomScriptLog(ctx, sesRoom); err != ErrPermissionDenied {
		t.Errorf("stranger RoomScriptLog = %v", err)
	}
	if it := k.store.item(10); it.Script != src || !it.ScriptEnabled {
		t.Fatalf("a refused save changed the lamp: %+v", it)
	}

	// The creator, the owner and an admin keep their rights; the lamp's creator has
	// none over the room's own script.
	for name, id := range map[string]int{"creator": kitBob, "owner": kitAlice, "admin": kitDave} {
		s := k.sessionFor(id)
		if info, err := s.ItemScript(ctx, sesRoom, "lamp"); err != nil || !info.CanEdit {
			t.Errorf("%s ItemScript = %+v, %v", name, info, err)
		}
		if _, err := s.ItemScriptLog(ctx, sesRoom, "lamp"); err != nil {
			t.Errorf("%s ItemScriptLog = %v", name, err)
		}
		if err := s.SetItemScript(ctx, sesRoom, "lamp", src, true); err != nil {
			t.Errorf("%s SetItemScript = %v", name, err)
		}
	}
	if rinfo, err := k.sessionFor(kitBob).RoomScript(ctx, sesRoom); err != nil || rinfo.CanEdit {
		t.Fatalf("lamp creator RoomScript = %+v, %v", rinfo, err)
	}
	for name, id := range map[string]int{"owner": kitAlice, "admin": kitDave} {
		if _, err := k.sessionFor(id).RoomScriptLog(ctx, sesRoom); err != nil {
			t.Errorf("%s RoomScriptLog = %v", name, err)
		}
	}
}

func TestSavesRecordTheEditorAndWhyItWasDisabled(t *testing.T) {
	k, src := sessionKit(t)
	ctx := context.Background()
	alice := k.sessionFor(kitAlice)
	if err := alice.SetItemScript(ctx, sesRoom, "lamp", src, false); err != nil {
		t.Fatal(err)
	}
	info, _ := k.sessionFor(kitBob).ItemScript(ctx, sesRoom, "lamp")
	if info.Enabled || info.DisabledReason != "disabled by alice" || info.AuthorID != kitBob {
		t.Fatalf("after alice disabled it: %+v", info)
	}
	if err := alice.SetItemScript(ctx, sesRoom, "lamp", src, true); err != nil {
		t.Fatal(err)
	}
	info, _ = k.sessionFor(kitBob).ItemScript(ctx, sesRoom, "lamp")
	if !info.Enabled || info.DisabledReason != "" || info.AuthorID != kitAlice {
		t.Fatalf("after alice re-enabled it: %+v", info)
	}
}

func TestSaveValidation(t *testing.T) {
	k, src := sessionKit(t)
	ctx := context.Background()
	alice := k.sessionFor(kitAlice)
	if err := alice.SetItemScript(ctx, sesRoom, "nothing", src, true); err != ErrItemNotFound {
		t.Fatalf("missing item = %v", err)
	}
	if err := alice.SetItemScript(ctx, sesRoom, "lamp", strings.Repeat("-", WorldScriptMaxLength+1), true); err != ErrScriptTooLong {
		t.Fatalf("oversized = %v", err)
	}
	bad := k.script(&fakeScript{loadErr: errors.New("unexpected symbol")})
	var scriptErr *ScriptError
	if err := alice.SetItemScript(ctx, sesRoom, "lamp", bad, true); !errors.As(err, &scriptErr) {
		t.Fatalf("a script that does not compile = %v, want *ScriptError", err)
	}
	if it := k.store.item(10); it.Script != src || !it.ScriptEnabled {
		t.Fatalf("a rejected save replaced the old script: %+v", it)
	}
}

func TestListingsStillBlankTheSource(t *testing.T) {
	k, _ := sessionKit(t)
	ctx := context.Background()
	carol := k.sessionFor(kitCarol)
	items, err := carol.ListItems(ctx, sesRoom)
	if err != nil || len(items) != 1 || items[0].Script != "" || !items[0].ScriptEnabled {
		t.Fatalf("ListItems = %+v, %v", items, err)
	}
	if item, err := carol.GetItemBySlug(ctx, sesRoom, "lamp"); err != nil || item.Script != "" {
		t.Fatalf("GetItemBySlug = %+v, %v", item, err)
	}
	rooms, err := carol.ListRooms(ctx)
	if err != nil || len(rooms) != 1 || rooms[0].Script != "" {
		t.Fatalf("ListRooms = %+v, %v", rooms, err)
	}
	if room, err := carol.GetRoomBySlug(ctx, "workshop"); err != nil || room.Script != "" {
		t.Fatalf("GetRoomBySlug = %+v, %v", room, err)
	}
}

// The caps on enabled scripted items, per room and per creating member.
func TestScriptedItemCaps(t *testing.T) {
	k := newKit(t, func(c *WorldScriptConfig) { c.MaxScriptedItemsPerRoom, c.MaxScriptedItemsPerMember = 3, 4 })
	k.store.addRoom(1, "Workshop", kitAlice)
	k.store.addRoom(2, "Attic", kitAlice)
	src := k.script(&fakeScript{})
	for i, name := range []string{"one", "two", "three", "four"} {
		k.store.addItem(1, 10+i, name, kitBob, "")
	}
	k.store.addItem(1, 20, "carols", kitCarol, "")
	k.store.addItem(2, 30, "attic-one", kitBob, "")
	k.store.addItem(2, 31, "attic-two", kitBob, "")
	ctx := context.Background()
	bob, alice, carol := k.sessionFor(kitBob), k.sessionFor(kitAlice), k.sessionFor(kitCarol)
	program := func(s *WorldSession, room int, name string, on bool) error {
		return s.SetItemScript(ctx, room, name, src, on)
	}
	for _, name := range []string{"one", "two", "three"} {
		if err := program(bob, 1, name, true); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := program(bob, 1, "four", true); !errors.Is(err, ErrTooManyScripts) || !strings.Contains(err.Error(), "this room") {
		t.Fatalf("fourth item in a room = %v", err)
	}
	if err := program(alice, 1, "four", true); !errors.Is(err, ErrTooManyScripts) {
		t.Fatalf("the owner hits the same cap = %v", err)
	}
	if err := program(bob, 1, "one", true); err != nil {
		t.Fatalf("re-saving at the limit: %v", err)
	}
	if err := program(bob, 1, "four", false); err != nil {
		t.Fatalf("saving without enabling: %v", err)
	}
	if err := program(bob, 1, "one", false); err != nil {
		t.Fatal(err)
	}
	if err := program(bob, 1, "four", true); err != nil {
		t.Fatalf("after freeing a slot: %v", err)
	}
	if err := program(bob, 1, "one", true); !errors.Is(err, ErrTooManyScripts) {
		t.Fatalf("re-enabling over the limit = %v", err)
	}
	if err := program(carol, 1, "carols", true); !errors.Is(err, ErrTooManyScripts) {
		t.Fatalf("another member in the full room = %v", err)
	}
	// Per member, across rooms: bob has three in the workshop, so the second in the
	// attic is his fourth and the next is refused.
	if err := program(bob, 2, "attic-one", true); err != nil {
		t.Fatalf("attic: %v", err)
	}
	if err := program(bob, 2, "attic-two", true); !errors.Is(err, ErrTooManyScripts) || !strings.Contains(err.Error(), "across all rooms") {
		t.Fatalf("over the per-member cap = %v", err)
	}
	if err := program(bob, 1, "two", false); err != nil {
		t.Fatal(err)
	}
	if err := program(bob, 2, "attic-two", true); err != nil {
		t.Fatalf("after freeing a member slot: %v", err)
	}
}

// --- administration -------------------------------------------------------------

func TestScriptAdminMethodsRequireAnAdministrator(t *testing.T) {
	k, _ := sessionKit(t)
	ctx := context.Background()
	for name, id := range map[string]int{"owner": kitAlice, "creator": kitBob, "stranger": kitCarol} {
		s := k.sessionFor(id)
		checks := map[string]error{}
		_, checks["status"] = s.ScriptingStatus(ctx)
		checks["set"] = s.SetScriptingEnabled(ctx, false)
		_, checks["list"] = s.ListScriptedObjects(ctx)
		_, checks["disable"] = s.DisableScript(ctx, "workshop/lamp", "x")
		_, checks["ban"] = s.BanScripter(ctx, "bob", "x")
		_, checks["unban"] = s.UnbanScripter(ctx, "bob")
		_, checks["bans"] = s.ScriptBans(ctx)
		for call, err := range checks {
			if err != ErrPermissionDenied {
				t.Errorf("%s %s = %v, want permission denied", name, call, err)
			}
		}
	}
	if !k.store.item(10).ScriptEnabled || k.store.scriptingOff || len(k.store.bans) != 0 {
		t.Fatal("a refused call changed something")
	}
	if status, err := k.sessionFor(kitDave).ScriptingStatus(ctx); err != nil || !status.Enabled {
		t.Fatalf("admin status = %+v, %v", status, err)
	}
}

func TestAdminListShowsEveryScriptedObject(t *testing.T) {
	k, _ := sessionKit(t)
	k.store.addItem(sesRoom, 11, "rock", kitBob, "") // not scripted: not listed
	alice := k.sessionFor(kitAlice)
	if err := alice.SetItemScript(context.Background(), sesRoom, "lamp", k.store.item(10).Script, false); err != nil {
		t.Fatal(err)
	}
	objects, err := k.sessionFor(kitDave).ListScriptedObjects(context.Background())
	if err != nil || len(objects) != 2 || objects[0].Path != "workshop" || objects[1].Path != "workshop/lamp" {
		t.Fatalf("objects = %+v, %v", objects, err)
	}
	room, lamp := objects[0], objects[1]
	if room.Owner != "alice" || room.Author != "alice" || !room.Enabled {
		t.Errorf("room entry = %+v", room)
	}
	if lamp.Owner != "bob" || lamp.Author != "bob" || lamp.Enabled || lamp.DisabledReason != "disabled by alice" {
		t.Errorf("lamp entry = %+v", lamp)
	}
	text := strings.Join(FormatScriptList(objects), "\n")
	for _, want := range []string{"PATH", "workshop/lamp", "disabled by alice", "off"} {
		if !strings.Contains(text, want) {
			t.Errorf("formatted list lacks %q:\n%s", want, text)
		}
	}
}

// An administrator's disable: flag and reason, a notice for the author, and the
// running script stops at once through Refresh.
func TestAdminDisableStopsTheScriptAndTellsTheAuthor(t *testing.T) {
	k, src := sessionKit(t)
	k.store.setRoomScript(sesRoom, "", false) // only the lamp runs
	k.store.setItemSource(10, src, true)
	_, bob := k.joinSession(sesRoom, kitBob)
	dave := k.sessionFor(kitDave)
	drain(bob.Events)
	eng := k.engineOf(src)

	changed, err := dave.DisableScript(context.Background(), "workshop/lamp", "too noisy")
	if err != nil || !changed {
		t.Fatalf("DisableScript = %v, %v", changed, err)
	}
	it := k.store.item(10)
	if it.ScriptEnabled || it.ScriptDisabledReason != "disabled by an administrator: too noisy" {
		t.Fatalf("lamp after disable: %+v", it)
	}
	k.pump() // the Refresh the session queued
	if eng.closes != 1 || k.objects(sesRoom) != 0 {
		t.Fatalf("the running script was not stopped: closes=%d objects=%d", eng.closes, k.objects(sesRoom))
	}
	var lines []string
	for _, m := range drain(bob.Events) {
		if strings.HasPrefix(m.Body, "* [notice] ") {
			lines = append(lines, m.Body)
		}
	}
	if len(lines) != 1 || !strings.Contains(lines[0], `Your script on "lamp" in Workshop was switched off by an administrator: too noisy.`) {
		t.Fatalf("bob (connected) saw %q", lines)
	}
	if all, unread := k.store.noticesFor(kitBob); len(all) != 1 || len(unread) != 0 {
		t.Fatalf("notices stored %d, unread %d; want 1 and 0 (shown live)", len(all), len(unread))
	}
	if changed, err := dave.DisableScript(context.Background(), "workshop/lamp", "again"); err != nil || changed {
		t.Fatalf("second DisableScript = %v, %v", changed, err)
	}
}

// What forumctl does -- a ScriptAdmin on the same database, no in-process call --
// reaches the running runtime through the epoch within a tick.
func TestAdminDisableFromAnotherProcessTakesEffectThroughTheEpoch(t *testing.T) {
	k, src := sessionKit(t)
	k.store.setRoomScript(sesRoom, "", false)
	k.join(sesRoom, "alice")
	k.advance(time.Second) // the poll records the epoch
	eng := k.engineOf(src)
	if _, _, err := NewScriptAdmin(k.store).Disable(context.Background(), "workshop/lamp", "from the shell"); err != nil {
		t.Fatal(err)
	}
	if eng.closes != 0 {
		t.Fatal("stopped before the runtime polled")
	}
	k.advance(time.Second)
	if eng.closes != 1 || k.objects(sesRoom) != 0 {
		t.Fatalf("the epoch bump did not stop it: closes=%d", eng.closes)
	}
}

func TestBanDisablesTheirScriptsAndBlocksEnablingUntilUnbanned(t *testing.T) {
	k, src := sessionKit(t)
	k.store.setRoomScript(sesRoom, "", false)
	k.store.addItem(sesRoom, 11, "clock", kitBob, src)
	k.store.addItem(sesRoom, 12, "flag", kitBob, src)
	for _, id := range []int{11, 12} {
		k.store.item(id).ScriptAuthorID, k.store.item(id).VerbsKnown = kitBob, true
	}
	k.store.item(11).ScriptAuthorID = kitAlice // alice edited the clock last
	k.store.item(12).ScriptEnabled = false     // the flag is already off
	ctx := context.Background()
	dave, bob := k.sessionFor(kitDave), k.sessionFor(kitBob)

	disabled, err := dave.BanScripter(ctx, "bob", "spamming")
	if err != nil || strings.Join(disabled, ",") != "workshop/lamp" {
		t.Fatalf("BanScripter = %v, %v; want only bob's enabled script that he last edited", disabled, err)
	}
	if k.store.item(10).ScriptEnabled || !k.store.item(11).ScriptEnabled {
		t.Fatal("the wrong scripts were switched off")
	}
	if k.store.item(10).ScriptDisabledReason != "scripting suspended by an administrator: spamming" {
		t.Fatalf("reason = %q", k.store.item(10).ScriptDisabledReason)
	}
	err = bob.SetItemScript(ctx, sesRoom, "lamp", src, true)
	if !errors.Is(err, ErrScriptingSuspended) || !strings.Contains(err.Error(), "spamming") {
		t.Fatalf("a banned member enabling = %v", err)
	}
	if err := bob.SetItemScript(ctx, sesRoom, "lamp", src, false); err != nil {
		t.Fatalf("a banned member switching off = %v", err)
	}
	if all, _ := k.store.noticesFor(kitBob); len(all) != 1 || !strings.Contains(all[0], "suspended by an administrator: spamming") || !strings.Contains(all[0], "workshop/lamp") {
		t.Fatalf("bob's notices = %q", all)
	}
	if bans, err := dave.ScriptBans(ctx); err != nil || len(bans) != 1 || bans[0].Username != "bob" || bans[0].Reason != "spamming" {
		t.Fatalf("bans = %+v, %v", bans, err)
	}

	if was, err := dave.UnbanScripter(ctx, "bob"); err != nil || !was {
		t.Fatalf("UnbanScripter = %v, %v", was, err)
	}
	if k.store.item(10).ScriptEnabled {
		t.Fatal("unbanning switched the script back on")
	}
	if err := bob.SetItemScript(ctx, sesRoom, "lamp", src, true); err != nil {
		t.Fatalf("enabling after the unban = %v", err)
	}
	if was, _ := dave.UnbanScripter(ctx, "bob"); was {
		t.Fatal("unbanning twice reported a ban")
	}
	if _, err := dave.BanScripter(ctx, "nobody", ""); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("banning an unknown member = %v", err)
	}
}

func TestAdminTargetsAreResolved(t *testing.T) {
	k, _ := sessionKit(t)
	k.store.addItem(sesRoom, 11, "rock", kitBob, "")
	dave := k.sessionFor(kitDave)
	for _, tc := range []struct {
		target string
		want   error
	}{
		{"nowhere/lamp", ErrRoomNotFound}, {"workshop/nothing", ErrItemNotFound}, {"workshop/rock", ErrScriptTargetNoScript},
		{"workshop/lamp/extra", ErrScriptTargetInvalid}, {"workshop/", ErrScriptTargetInvalid}, {"", ErrScriptTargetInvalid},
	} {
		if _, err := dave.DisableScript(context.Background(), tc.target, ""); !errors.Is(err, tc.want) {
			t.Errorf("DisableScript(%q) = %v, want %v", tc.target, err, tc.want)
		}
	}
	if changed, err := dave.DisableScript(context.Background(), "Workshop", "r"); err != nil || !changed {
		t.Fatalf("room target = %v, %v", changed, err)
	}
	if changed, err := dave.DisableScript(context.Background(), " Workshop/Lamp ", "r"); err != nil || !changed {
		t.Fatalf("item target = %v, %v", changed, err)
	}
}

func TestAdminSwitchViaSessionStopsAndRestoresScripts(t *testing.T) {
	k, src := sessionKit(t)
	k.store.setRoomScript(sesRoom, "", false)
	k.join(sesRoom, "alice")
	dave := k.sessionFor(kitDave)
	eng := k.engineOf(src)
	if err := dave.SetScriptingEnabled(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	k.pump() // Refresh
	if eng.closes != 1 {
		t.Fatal("switching off did not stop the script")
	}
	if status, _ := dave.ScriptingStatus(context.Background()); status.Enabled {
		t.Fatal("status says on")
	}
	if err := dave.SetScriptingEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	k.pump()
	if len(k.enginesOf(src)) != 2 || k.objects(sesRoom) != 1 {
		t.Fatalf("switching on did not restore the occupied room: %d engines", len(k.enginesOf(src)))
	}
}

// --- ignores through a session -------------------------------------------------

func TestIgnoreItemCommandsOnTheSession(t *testing.T) {
	k, _ := sessionKit(t)
	k.store.addItem(sesRoom, 11, "rock", kitBob, "")
	ctx := context.Background()
	carol := k.sessionFor(kitCarol)
	if err := carol.IgnoreItem(ctx, sesRoom, "lamp"); err != nil {
		t.Fatal(err)
	}
	if err := carol.IgnoreItem(ctx, sesRoom, "lamp"); err != nil { // idempotent
		t.Fatal(err)
	}
	if err := carol.IgnoreItem(ctx, sesRoom, "rock"); err != nil { // any item, scripted or not
		t.Fatal(err)
	}
	if err := carol.IgnoreItem(ctx, sesRoom, "nothing"); err != ErrItemNotFound {
		t.Fatalf("ignoring a missing item = %v", err)
	}
	ignored, err := carol.IgnoredItems(ctx, sesRoom)
	if err != nil || len(ignored) != 0 && ignored[0].Script != "" {
		t.Fatalf("IgnoredItems = %+v, %v", ignored, err)
	}
	if was, err := carol.UnignoreItem(ctx, sesRoom, "lamp"); err != nil || !was {
		t.Fatalf("UnignoreItem = %v, %v", was, err)
	}
	if was, err := carol.UnignoreItem(ctx, sesRoom, "lamp"); err != nil || was {
		t.Fatalf("second UnignoreItem = %v, %v; want false, nil", was, err)
	}
	if ids, _ := k.store.ListWorldItemIgnores(ctx, kitCarol); len(ids) != 1 || ids[0] != 11 {
		t.Fatalf("stored ignores = %v", ids)
	}
	if ids, _ := k.store.ListWorldItemIgnores(ctx, kitBob); len(ids) != 0 {
		t.Fatalf("another member's ignores = %v", ids)
	}
}
