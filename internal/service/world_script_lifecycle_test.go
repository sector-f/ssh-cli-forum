package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/script"
)

// Activation, idling, reloading and the verb/examine/compile paths.

const lifeRoom = 1

func lifeKit(t *testing.T) *kit {
	t.Helper()
	k := newKit(t)
	k.store.addRoom(lifeRoom, "Workshop", kitAlice)
	return k
}

func TestActivationLoadsEnabledScriptsOnceAndIdlingClosesThem(t *testing.T) {
	k := lifeKit(t)
	roomSrc := k.script(&fakeScript{})
	itemSrc := k.script(&fakeScript{})
	offSrc := k.script(&fakeScript{})
	k.store.setRoomScript(lifeRoom, roomSrc, true)
	k.store.addItem(lifeRoom, 10, "lamp", kitBob, itemSrc)
	k.store.addItem(lifeRoom, 11, "dead", kitBob, offSrc)
	k.store.setItemSource(11, offSrc, false) // disabled: must not load
	k.store.addItem(lifeRoom, 12, "rock", kitBob, "")

	if k.active(lifeRoom) {
		t.Fatal("room active before anyone joined")
	}
	alice := k.join(lifeRoom, "alice")
	if !k.active(lifeRoom) || k.objects(lifeRoom) != 2 {
		t.Fatalf("active=%v objects=%d, want the room script and the lamp", k.active(lifeRoom), k.objects(lifeRoom))
	}
	if len(k.engines) != 2 || len(k.enginesOf(offSrc)) != 0 {
		t.Fatalf("%d engines built (disabled script built: %v)", len(k.engines), len(k.enginesOf(offSrc)) != 0)
	}
	// A second occupant does not rebuild anything.
	k.join(lifeRoom, "bob")
	if len(k.engines) != 2 {
		t.Fatalf("a second member rebuilt the room's scripts (%d engines)", len(k.engines))
	}
	// One member leaving leaves the room active; the last leaving closes the scripts.
	k.leave(alice)
	if !k.active(lifeRoom) || k.engines[0].closes != 0 {
		t.Fatal("room torn down while a member remained")
	}
}

func TestLastMemberLeavingClosesEveryEngine(t *testing.T) {
	k := lifeKit(t)
	a, b := k.script(&fakeScript{}), k.script(&fakeScript{})
	k.store.setRoomScript(lifeRoom, a, true)
	k.store.addItem(lifeRoom, 10, "lamp", kitBob, b)
	alice := k.join(lifeRoom, "alice")
	k.leave(alice)
	if k.active(lifeRoom) {
		t.Fatal("room still active")
	}
	for _, e := range k.engines {
		if e.closes != 1 {
			t.Fatalf("engine %s closed %d times, want once", e.src, e.closes)
		}
	}
	// And coming back builds fresh engines.
	k.join(lifeRoom, "alice")
	if len(k.engines) != 4 || k.objects(lifeRoom) != 2 {
		t.Fatalf("%d engines, %d objects after reactivation, want 4 and 2", len(k.engines), k.objects(lifeRoom))
	}
}

// An activation can race with an idle notice that was queued before it: only a
// room that is still empty is torn down.
func TestIdleNoticeForARoomThatFilledAgainIsIgnored(t *testing.T) {
	k := lifeKit(t)
	src := k.script(&fakeScript{})
	k.store.addItem(lifeRoom, 10, "lamp", kitBob, src)
	k.join(lifeRoom, "alice")
	k.rt.RoomIdled(lifeRoom) // stale: alice is still here
	k.pump()
	if !k.active(lifeRoom) || k.engineOf(src).closes != 0 {
		t.Fatal("a stale idle notice tore down an occupied room")
	}
}

func TestReloadRebuildsAnActiveRoomFromTheStoreAndIgnoresIdleOnes(t *testing.T) {
	k := lifeKit(t)
	oldSrc, newSrc := k.script(&fakeScript{}), k.script(&fakeScript{})
	k.store.addItem(lifeRoom, 10, "lamp", kitBob, oldSrc)

	k.rt.Reload(lifeRoom) // idle room: nothing to rebuild
	k.pump()
	if len(k.engines) != 0 || k.active(lifeRoom) {
		t.Fatal("reloading an idle room built something")
	}

	k.join(lifeRoom, "alice")
	old := k.engineOf(oldSrc)
	k.store.setItemSource(10, newSrc, true) // the author saves a new version
	k.rt.Reload(lifeRoom)
	k.pump()
	if old.closes != 1 {
		t.Fatalf("the old engine was closed %d times, want once", old.closes)
	}
	if len(k.enginesOf(newSrc)) != 1 || k.objects(lifeRoom) != 1 {
		t.Fatal("the new version was not loaded")
	}
	k.say(lifeRoom, "alice", "hi")
	if old.count("say") != 0 || k.engineOf(newSrc).count("say") != 1 {
		t.Fatal("events reached the old version")
	}
}

func TestDeletedItemIsClosedOnReload(t *testing.T) {
	k := lifeKit(t)
	src := k.script(&fakeScript{})
	k.store.addItem(lifeRoom, 10, "lamp", kitBob, src)
	k.join(lifeRoom, "alice")
	eng := k.engineOf(src)
	k.store.deleteItem(10)
	k.rt.Reload(lifeRoom)
	k.rt.Forget(WorldOwnerItem, 10)
	k.pump()
	if eng.closes != 1 || k.objects(lifeRoom) != 0 {
		t.Fatalf("deleted item: closes=%d objects=%d", eng.closes, k.objects(lifeRoom))
	}
	k.say(lifeRoom, "alice", "anyone?")
	if eng.count("say") != 0 {
		t.Fatal("a deleted item's script still heard the room")
	}
}

func TestAScriptThatFailsToLoadIsLoggedAndSkippedWithoutHurtingTheOthers(t *testing.T) {
	k := lifeKit(t)
	bad := k.script(&fakeScript{loadErr: errors.New("syntax error near 'end'")})
	good := k.script(&fakeScript{})
	k.store.addItem(lifeRoom, 10, "broken", kitBob, bad)
	k.store.addItem(lifeRoom, 11, "fine", kitBob, good)
	k.join(lifeRoom, "alice")
	if k.objects(lifeRoom) != 1 {
		t.Fatalf("%d objects loaded, want only the good one", k.objects(lifeRoom))
	}
	if !strings.Contains(k.logOf(WorldOwnerItem, 10), "script failed to load: syntax error near 'end'") {
		t.Fatalf("log:\n%s", k.logOf(WorldOwnerItem, 10))
	}
	k.say(lifeRoom, "alice", "hi")
	if k.engineOf(good).count("say") != 1 {
		t.Fatal("the good script did not run")
	}
}

func TestEventsCarryActorTextAndArgsAndOnlyHumanEventsReachScripts(t *testing.T) {
	k := lifeKit(t)
	src := k.script(&fakeScript{verbs: []string{"sign"}})
	k.store.addItem(lifeRoom, 10, "book", kitBob, src)
	alice := k.join(lifeRoom, "alice")
	k.say(lifeRoom, "alice", "hello there")
	k.leave(alice)
	k.join(lifeRoom, "carol")
	eng := k.engineOf(src)
	// The room emptied and refilled: first engine saw enter, say, leave.
	first := k.enginesOf(src)[0]
	if got := strings.Join(first.kinds(), ","); got != "enter,say,leave" {
		t.Fatalf("first activation saw %s", got)
	}
	if first.events[0].Actor != "alice" || first.events[1].Actor != "alice" || first.events[1].Text != "hello there" {
		t.Fatalf("events = %+v", first.events)
	}
	if eng == first || strings.Join(eng.kinds(), ",") != "enter" {
		t.Fatalf("second activation saw %v", eng.kinds())
	}
	// Other event kinds in the hub (emotes, item placement) are not script events.
	k.hub.Publish(WorldMessage{Kind: WorldEventEmote, RoomID: lifeRoom, Username: "bob", Body: "bob waves"})
	k.pump()
	if len(eng.events) != 1 {
		t.Fatalf("an emote reached a script: %v", eng.kinds())
	}
}

func TestEventsInRoomsWithNoScriptsAreFree(t *testing.T) {
	k := lifeKit(t)
	k.store.addItem(lifeRoom, 10, "rock", kitBob, "")
	k.join(lifeRoom, "alice")
	k.say(lifeRoom, "alice", "hi")
	if len(k.engines) != 0 {
		t.Fatal("an engine was built for an unscripted room")
	}
	if len(k.rt.owners) != 0 {
		t.Fatal("an unscripted room created owner budgets")
	}
}

// --- Examine --------------------------------------------------------------------------

// examineKit has a book (item 10) that whispers to whoever examines it.
func examineKit(t *testing.T) *kit {
	t.Helper()
	k := lifeKit(t)
	src := k.script(&fakeScript{run: func(ev script.Event, out script.Emitter) error {
		if ev.Kind == "examine" {
			out.Tell(ev.Actor, "the book is open")
		}
		return nil
	}})
	k.store.addItem(lifeRoom, 10, "book", kitBob, src)
	return k
}

func sessionFor(k *kit, userID int, sessionID uint64) *WorldSession {
	users := fakeUsers{users: map[int]User{}}
	for name, id := range kitUsers {
		users.users[id] = User{ID: id, Username: name, Role: RoleMember, Status: StatusActive}
	}
	return &WorldSession{store: k.store, users: users, hub: k.hub, runtime: k.rt, actorID: userID, sessionID: sessionID}
}

func TestExamineRunsOnExamineForAPresentMemberOnly(t *testing.T) {
	k := examineKit(t)
	src := k.store.item(10).Script
	alice := k.join(lifeRoom, "alice") // session id 1001
	drain(alice.Events)
	eng := k.engineOf(src)

	present := sessionFor(k, kitAlice, 1001)
	item, err := present.ExamineItem(context.Background(), lifeRoom, "book")
	if err != nil || item.Name != "book" || item.Script != "" {
		t.Fatalf("ExamineItem = %+v, %v; want the item with its source hidden", item, err)
	}
	k.pump()
	if got := eng.count("examine"); got != 1 {
		t.Fatalf("on_examine ran %d times, want 1", got)
	}
	if ev := eng.events[len(eng.events)-1]; ev.Actor != "alice" {
		t.Fatalf("examine actor = %q", ev.Actor)
	}
	if lines := scriptLines(alice); len(lines) != 1 || lines[0] != "* book whispers to you: the book is open" {
		t.Fatalf("whisper = %q", lines)
	}

	// carol is not in the room: she reads the description but triggers nothing.
	absent := sessionFor(k, kitCarol, 2002)
	if item, err := absent.ExamineItem(context.Background(), lifeRoom, "book"); err != nil || item.Description != "A thing." {
		t.Fatalf("ExamineItem while absent = %+v, %v", item, err)
	}
	k.pump()
	if got := eng.count("examine"); got != 1 {
		t.Fatalf("an absent examiner triggered on_examine (%d runs)", got)
	}
}

func TestExamineOfUnscriptedAndUnknownItems(t *testing.T) {
	k := examineKit(t)
	k.store.addItem(lifeRoom, 11, "rock", kitBob, "")
	k.join(lifeRoom, "alice")
	s := sessionFor(k, kitAlice, 1001)
	before := len(k.engines)
	if item, err := s.ExamineItem(context.Background(), lifeRoom, "rock"); err != nil || item.Name != "rock" {
		t.Fatalf("ExamineItem(rock) = %+v, %v", item, err)
	}
	k.pump()
	if len(k.engines) != before {
		t.Fatal("examining a plain item built an engine")
	}
	if _, err := s.ExamineItem(context.Background(), lifeRoom, "nothing"); err != ErrItemNotFound {
		t.Fatalf("ExamineItem(missing) = %v, want ErrItemNotFound", err)
	}
}

// A disabled item is not asked at all, and a tripped one is skipped by the runtime.
func TestExamineSkipsDisabledAndTrippedScripts(t *testing.T) {
	k := examineKit(t)
	src := k.store.item(10).Script
	k.join(lifeRoom, "alice")
	eng := k.engineOf(src)
	k.rt.findObject(lifeRoom, objectKey{WorldOwnerItem, 10}).tripped = true
	k.examine(lifeRoom, 10, "alice")
	if eng.count("examine") != 0 {
		t.Fatal("a tripped object was examined")
	}
}

// Examine only queues: when the loop is badly behind, the event is dropped
// rather than blocking the caller.
func TestExamineIsDroppedWhenTheInboxIsFull(t *testing.T) {
	k := examineKit(t)
	src := k.store.item(10).Script
	k.join(lifeRoom, "alice")
	eng := k.engineOf(src)
	for len(k.rt.inbox) < cap(k.rt.inbox) {
		k.rt.inbox <- func() {}
	}
	k.rt.Examine(lifeRoom, 10, "alice") // must return, not block
	k.pump()
	if got := eng.count("examine"); got != 0 {
		t.Fatalf("an examine was queued behind a full inbox (%d runs)", got)
	}
	k.examine(lifeRoom, 10, "alice") // with room in the inbox it goes through
	if got := eng.count("examine"); got != 1 {
		t.Fatalf("examine ran %d times, want 1", got)
	}
}

// --- UseItem, ItemVerbs, CheckSource ----------------------------------------------------

// UseItem checks what it can in the caller's goroutine, so a typo or a plain item
// is refused at once, and queues the rest.
func TestUseItemRules(t *testing.T) {
	k := lifeKit(t)
	src := k.script(&fakeScript{verbs: []string{"sign"}})
	k.store.addItem(lifeRoom, 10, "book", kitBob, src)
	k.store.item(10).Verbs, k.store.item(10).VerbsKnown = []string{"sign"}, true
	k.store.addItem(lifeRoom, 11, "rock", kitBob, "")
	alice, sub := k.joinSession(lifeRoom, kitAlice)
	eng := k.engineOf(src)
	ctx := context.Background()

	use := func(slug, verb string, args ...string) error { return alice.UseItem(ctx, lifeRoom, slug, verb, args) }
	if err := use("book", "dance"); err != ErrVerbUnknown {
		t.Fatalf("unknown verb = %v, want ErrVerbUnknown", err)
	}
	if err := use("rock", "sign"); err != ErrItemNotScripted {
		t.Fatalf("plain item = %v, want ErrItemNotScripted", err)
	}
	if err := use("nothing", "sign"); err != ErrItemNotFound {
		t.Fatalf("missing item = %v, want ErrItemNotFound", err)
	}
	if err := use("book", "sign", "bad\x1b[2Jarg"); err != ErrVerbInvalid {
		t.Fatalf("control characters = %v, want ErrVerbInvalid", err)
	}
	if err := k.sessionFor(kitCarol).UseItem(ctx, lifeRoom, "book", "sign", nil); err != ErrPermissionDenied {
		t.Fatalf("a member who is not in the room = %v, want ErrPermissionDenied", err)
	}
	k.pump()
	if got := eng.count("verb"); got != 0 {
		t.Fatalf("a refused request reached the script (%d verbs)", got)
	}
	if got := systemLines(sub); len(got) != 0 {
		t.Fatalf("refusals were also told as system lines: %q", got)
	}
	if err := use("book", "sign", "a", "b"); err != nil {
		t.Fatalf("known verb = %v", err)
	}
	if got := eng.count("verb"); got != 0 {
		t.Fatal("UseItem ran the handler before the loop got to it")
	}
	k.pump()
	ev := eng.events[len(eng.events)-1]
	if ev.Kind != "verb" || ev.Verb != "sign" || ev.Actor != "alice" || strings.Join(ev.Args, ",") != "a,b" {
		t.Fatalf("verb event = %+v", ev)
	}

	// A script that is enabled in the database but not running (it failed to load)
	// is reported by the loop: there is nothing live to run the verb.
	k2 := lifeKit(t)
	broken := k2.script(&fakeScript{loadErr: errors.New("boom"), verbs: []string{"sign"}})
	k2.store.addItem(lifeRoom, 10, "book", kitBob, broken)
	k2.store.item(10).Verbs, k2.store.item(10).VerbsKnown = []string{"sign"}, true
	alice2, sub2 := k2.joinSession(lifeRoom, kitAlice)
	if err := alice2.UseItem(ctx, lifeRoom, "book", "sign", nil); err != nil {
		t.Fatalf("UseItem = %v, want nil: the loop reports it", err)
	}
	k2.pump()
	if got := systemLines(sub2); !eq(got, "* book no longer responds to commands.") {
		t.Fatalf("alice was told %q", got)
	}
}

// A script saved before verbs were recorded cannot be checked in the caller's
// goroutine; the loop checks the verb against the live script and says so.
func TestUseItemOfALegacyScriptIsCheckedByTheLoop(t *testing.T) {
	k := lifeKit(t)
	src := k.script(&fakeScript{verbs: []string{"sign"}})
	k.store.addItem(lifeRoom, 10, "book", kitBob, src)               // VerbsKnown is false
	alice, sub := k.joinSession(lifeRoom, kitAlice)                  // loading the room backfills the verbs...
	k.store.item(10).Verbs, k.store.item(10).VerbsKnown = nil, false // ...so undo that: say the write was lost
	if err := alice.UseItem(context.Background(), lifeRoom, "book", "dance", nil); err != nil {
		t.Fatalf("UseItem = %v, want nil", err)
	}
	k.pump()
	if got := systemLines(sub); !eq(got, `* book does not respond to "dance".`) {
		t.Fatalf("alice was told %q", got)
	}
	if err := alice.UseItem(context.Background(), lifeRoom, "book", "sign", nil); err != nil {
		t.Fatal(err)
	}
	k.pump()
	if got := k.engineOf(src).count("verb"); got != 1 {
		t.Fatalf("the known verb ran %d times, want 1", got)
	}
}

// When the loop's inbox is full the request is refused on the spot.
func TestUseItemRefusesAtOnceWhenTheInboxIsFull(t *testing.T) {
	k := lifeKit(t)
	src := k.script(&fakeScript{verbs: []string{"sign"}})
	k.store.addItem(lifeRoom, 10, "book", kitBob, src)
	for i := 0; i < scriptInboxSize; i++ {
		k.rt.inbox <- func() {}
	}
	err := k.rt.UseItem(lifeRoom, *k.store.item(10), "alice", "sign", nil)
	if err != ErrScriptBusy {
		t.Fatalf("UseItem into a full inbox = %v, want ErrScriptBusy", err)
	}
}

func TestItemVerbsOfAnActiveAndAnIdleRoom(t *testing.T) {
	k := lifeKit(t)
	src := k.script(&fakeScript{verbs: []string{"read", "sign"}})
	k.store.addItem(lifeRoom, 10, "book", kitBob, src)
	k.store.addItem(lifeRoom, 11, "rock", kitBob, "")
	k.store.addItem(lifeRoom, 12, "off", kitBob, src)
	k.store.setItemSource(12, src, false)
	book, rock, off := *k.store.item(10), *k.store.item(11), *k.store.item(12)

	// Idle room: the verb table is read from a throwaway compile, which is closed.
	verbs, err := k.verbs(lifeRoom, book)
	if err != nil || strings.Join(verbs, ",") != "read,sign" {
		t.Fatalf("ItemVerbs (idle) = %v, %v", verbs, err)
	}
	if len(k.engines) != 1 || k.engines[0].closes != 1 {
		t.Fatalf("idle path built %d engines, closed %d; want one throwaway, closed", len(k.engines), k.engines[0].closes)
	}
	if k.active(lifeRoom) {
		t.Fatal("asking for verbs activated the room")
	}
	// Unscripted and disabled items have no verbs and cost no compile.
	for _, it := range []WorldItem{rock, off} {
		if verbs, err := k.verbs(lifeRoom, it); err != nil || len(verbs) != 0 {
			t.Fatalf("ItemVerbs(%s) = %v, %v; want none", it.Name, verbs, err)
		}
	}
	if len(k.engines) != 1 {
		t.Fatalf("%d engines built, want only the one throwaway", len(k.engines))
	}
	// A script that does not compile has no verbs either.
	badSrc := k.script(&fakeScript{loadErr: errors.New("boom")})
	bad := book
	bad.Script = badSrc
	if verbs, err := k.verbs(lifeRoom, bad); err != nil || len(verbs) != 0 {
		t.Fatalf("ItemVerbs(broken) = %v, %v", verbs, err)
	}

	// Active room: the answer no longer comes from the live engine (that would
	// mean waiting for the run loop); it is the same throwaway compile, closed again.
	k.join(lifeRoom, "alice")
	built := len(k.engines)
	verbs, err = k.verbs(lifeRoom, book)
	if err != nil || strings.Join(verbs, ",") != "read,sign" || len(k.engines) != built+1 || k.engines[built].closes != 1 {
		t.Fatalf("ItemVerbs (active) = %v, %v with %d new engines", verbs, err, len(k.engines)-built)
	}
}

func TestCheckSourceCompilesInAThrowawayAndWrapsFailures(t *testing.T) {
	k := lifeKit(t)
	good := k.script(&fakeScript{})
	bad := k.script(&fakeScript{loadErr: errors.New("unexpected symbol")})
	if err := k.check(good); err != nil {
		t.Fatalf("CheckSource(good) = %v", err)
	}
	if len(k.engines) != 1 || k.engines[0].closes != 1 {
		t.Fatalf("the check engine was not closed")
	}
	err := k.check(bad)
	var scriptErr *ScriptError
	if !errors.As(err, &scriptErr) || !strings.Contains(err.Error(), "unexpected symbol") {
		t.Fatalf("CheckSource(bad) = %v, want a *ScriptError carrying the cause", err)
	}
}

// The production factory returns a real engine, and an explicit nil (not a typed
// nil inside the interface) when the source does not compile.
func TestDefaultFactoryBuildsTheLuaEngine(t *testing.T) {
	opts := script.Options{Name: "t"}
	eng, err := newLuaScript(`verbs = { hi = function() end }
tick = 30`, opts, nopStore{}, discardEmitter{})
	if err != nil || eng == nil {
		t.Fatalf("newLuaScript = %v, %v", eng, err)
	}
	defer eng.Close()
	if got := strings.Join(eng.Verbs(), ","); got != "hi" || eng.TickSeconds() != 30 {
		t.Fatalf("verbs %q, tick %d", got, eng.TickSeconds())
	}
	if err := eng.Dispatch(script.Event{Kind: "verb", Verb: "hi"}); err != nil {
		t.Fatal(err)
	}
	bad, err := newLuaScript("function (", opts, nopStore{}, discardEmitter{})
	if err == nil || bad != nil {
		t.Fatalf("newLuaScript(bad) = %v, %v; want an error and a nil engine", bad, err)
	}
	// A bare-struct runtime (as in the white-box tests) uses it too.
	rt := &WorldScriptRuntime{}
	if e, err := rt.compile("x = 1", opts, nopStore{}, discardEmitter{}); err != nil || e == nil {
		t.Fatalf("zero-value runtime compile = %v, %v", e, err)
	} else {
		e.Close()
	}
}
