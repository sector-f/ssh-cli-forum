package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// scriptWorld is a real store + hub + script runtime with fast timings.
type scriptWorld struct {
	t     *testing.T
	store *Store
	world *service.WorldService
	ctx   context.Context
	room  service.WorldRoom
	// sessions: alice owns the room, bob and carol are ordinary members.
	alice, bob, carol *service.WorldSession
}

func newScriptWorld(t *testing.T) *scriptWorld {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "scripts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, name := range []string{"alice", "bob", "carol"} {
		if _, err := store.db.ExecContext(ctx, "INSERT INTO invites(code, created_at, expires_at) VALUES (?, ?, '9999-12-31T23:59:59Z')", name+"-invite", nowText()); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.ExecContext(ctx, "INSERT INTO users(username, pubkey, invite_code, role, status, created_at) VALUES (?, x'01', ?, ?, 'active', ?)", name, name+"-invite", service.RoleMember, nowText()); err != nil {
			t.Fatal(err)
		}
	}
	world := service.NewWorldServiceWithConfig(store, store, service.WorldScriptConfig{
		Timeout:   500 * time.Millisecond,
		TickCheck: 5 * time.Millisecond,
		TickUnit:  10 * time.Millisecond,
		MinTick:   10 * time.Millisecond,
	})
	t.Cleanup(world.Close)
	w := &scriptWorld{t: t, store: store, world: world, ctx: ctx,
		alice: world.NewSession(1), bob: world.NewSession(2), carol: world.NewSession(3)}
	w.room, err = w.alice.CreateRoom(ctx, "Workshop", "A room.")
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// item places an item as bob and programs it.
func (w *scriptWorld) item(name, source string) service.WorldItem {
	w.t.Helper()
	if err := w.bob.CreateItem(w.ctx, w.room.ID, name, "A scripted thing."); err != nil {
		w.t.Fatal(err)
	}
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, service.Slugify(name), source, true); err != nil {
		w.t.Fatalf("SetItemScript(%s): %v", name, err)
	}
	item, err := w.store.GetWorldItemBySlug(w.ctx, w.room.ID, service.Slugify(name))
	if err != nil {
		w.t.Fatal(err)
	}
	return item
}

func (w *scriptWorld) join(s *service.WorldSession) service.WorldSubscription {
	w.t.Helper()
	sub, err := s.JoinRoom(w.ctx, w.room.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(sub.Cancel)
	return sub
}

// collect gathers events for d.
func collect(sub service.WorldSubscription, d time.Duration) []service.WorldMessage {
	var got []service.WorldMessage
	timer := time.After(d)
	for {
		select {
		case m, ok := <-sub.Events:
			if !ok {
				return got
			}
			got = append(got, m)
		case <-timer:
			return got
		}
	}
}

// waitFor returns the first event satisfying match, or fails the test.
func waitFor(t *testing.T, sub service.WorldSubscription, what string, match func(service.WorldMessage) bool) service.WorldMessage {
	t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		select {
		case m, ok := <-sub.Events:
			if !ok {
				t.Fatalf("subscription closed while waiting for %s", what)
			}
			if match(m) {
				return m
			}
		case <-timeout:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func fromScriptLine(user, body string) func(service.WorldMessage) bool {
	return func(m service.WorldMessage) bool {
		return m.Kind == service.WorldEventSay && m.Username == user && m.Body == body
	}
}

const parrotScript = `
tick = 1
function on_say(ev)
  self:set("heard", ev.text)
end
function on_tick(ev)
  local heard = self:get("heard")
  if heard then
    self:set("heard", nil)
    room.say(heard)
  end
end
`

func TestScriptParrotRepeatsOnTickWithoutHearingItself(t *testing.T) {
	w := newScriptWorld(t)
	w.item("parrot", parrotScript)
	alice := w.join(w.alice)
	w.join(w.bob)

	if err := w.bob.Say(w.ctx, w.room.ID, "squawk"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, alice, "the parrot to repeat the phrase", fromScriptLine("[parrot]", "squawk"))

	// It must not hear itself and repeat forever.
	extra := 0
	for _, m := range collect(alice, 300*time.Millisecond) {
		if m.Username == "[parrot]" {
			extra++
		}
	}
	if extra != 0 {
		t.Fatalf("parrot produced %d further lines, want none", extra)
	}
}

func TestScriptGreeterReactsToEnter(t *testing.T) {
	w := newScriptWorld(t)
	w.item("greeter", `
function on_enter(ev) room.say("welcome " .. ev.actor) end
function on_leave(ev) room.emote("waves goodbye to " .. ev.actor) end
`)
	alice := w.join(w.alice)
	bob := w.join(w.bob)
	waitFor(t, alice, "the greeting for bob", fromScriptLine("[greeter]", "welcome bob"))
	bob.Cancel()
	m := waitFor(t, alice, "the goodbye emote", func(m service.WorldMessage) bool { return m.Kind == service.WorldEventEmote })
	if m.Body != "* greeter waves goodbye to bob" {
		t.Fatalf("emote body = %q", m.Body)
	}
}

func TestScriptVerbs(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("guestbook", `
verbs = {
  sign = function(ev)
    self:set("entry", ev.actor .. ": " .. table.concat(ev.args, " "))
    room.say("signed by " .. ev.actor)
  end,
}
`)
	// Verbs are discoverable even while nobody is in the room.
	verbs, err := w.carol.ItemVerbs(w.ctx, w.room.ID, "guestbook")
	if err != nil || len(verbs) != 1 || verbs[0] != "sign" {
		t.Fatalf("ItemVerbs (idle room) = %v, %v", verbs, err)
	}

	if err := w.alice.UseItem(w.ctx, w.room.ID, "guestbook", "sign", []string{"hi"}); err != service.ErrPermissionDenied {
		t.Fatalf("UseItem while not present = %v, want permission denied", err)
	}
	alice := w.join(w.alice)
	if verbs, err := w.alice.ItemVerbs(w.ctx, w.room.ID, "guestbook"); err != nil || len(verbs) != 1 {
		t.Fatalf("ItemVerbs (active room) = %v, %v", verbs, err)
	}
	if err := w.alice.UseItem(w.ctx, w.room.ID, "guestbook", "sign", []string{"hello", "there"}); err != nil {
		t.Fatalf("UseItem: %v", err)
	}
	waitFor(t, alice, "the sign confirmation", fromScriptLine("[guestbook]", "signed by alice"))
	if v, ok, err := w.store.GetWorldObjectState(w.ctx, service.WorldOwnerItem, item.ID, "entry"); err != nil || !ok || v != `"alice: hello there"` {
		t.Fatalf("stored entry = %q, %v, %v", v, ok, err)
	}
	if err := w.alice.UseItem(w.ctx, w.room.ID, "guestbook", "dance", nil); err != service.ErrVerbUnknown {
		t.Fatalf("unknown verb = %v, want ErrVerbUnknown", err)
	}
	if err := w.alice.UseItem(w.ctx, w.room.ID, "guestbook", "sign", []string{"bad\x1b[2Jarg"}); err != service.ErrVerbInvalid {
		t.Fatalf("control characters in args = %v, want ErrVerbInvalid", err)
	}
	if err := w.bob.CreateItem(w.ctx, w.room.ID, "rock", "A rock."); err != nil {
		t.Fatal(err)
	}
	if err := w.alice.UseItem(w.ctx, w.room.ID, "rock", "sign", nil); err != service.ErrItemNotScripted {
		t.Fatalf("plain item = %v, want ErrItemNotScripted", err)
	}
}

func TestScriptOutputIsRateLimited(t *testing.T) {
	w := newScriptWorld(t)
	w.item("spammer", `
tick = 1
function on_tick() for i = 1, 100 do room.say("spam") end end
`)
	alice := w.join(w.alice)
	spam := 0
	for _, m := range collect(alice, 600*time.Millisecond) {
		if m.Username == "[spammer]" {
			spam++
		}
	}
	// 5 per handler, 30 per minute per object.
	if spam == 0 || spam > 30 {
		t.Fatalf("spammer produced %d lines, want between 1 and 30", spam)
	}
}

func TestScriptPermissionsAndValidation(t *testing.T) {
	w := newScriptWorld(t)
	if err := w.bob.CreateItem(w.ctx, w.room.ID, "lamp", "A lamp."); err != nil {
		t.Fatal(err)
	}
	ctx, room := w.ctx, w.room.ID

	if err := w.carol.SetItemScript(ctx, room, "lamp", "tick = 30", true); err != service.ErrPermissionDenied {
		t.Fatalf("stranger SetItemScript = %v, want permission denied", err)
	}
	if err := w.bob.SetItemScript(ctx, room, "lamp", "tick = 30", true); err != nil {
		t.Fatalf("creator SetItemScript = %v", err)
	}
	if err := w.alice.SetItemScript(ctx, room, "lamp", "tick = 60", true); err != nil {
		t.Fatalf("room owner SetItemScript = %v", err)
	}
	if err := w.alice.SetItemScript(ctx, room, "nothing", "x = 1", true); err != service.ErrItemNotFound {
		t.Fatalf("missing item = %v, want ErrItemNotFound", err)
	}

	// A broken script is rejected and the previous one is kept.
	err := w.alice.SetItemScript(ctx, room, "lamp", "function (", true)
	var scriptErr *service.ScriptError
	if !errorsAs(err, &scriptErr) {
		t.Fatalf("syntax error result = %v, want *ScriptError", err)
	}
	if src, on, err := w.alice.ItemScript(ctx, room, "lamp"); err != nil || src != "tick = 60" || !on {
		t.Fatalf("stored script after rejected save = %q, %v, %v", src, on, err)
	}
	if err := w.alice.SetItemScript(ctx, room, "lamp", strings.Repeat("-", service.WorldScriptMaxLength+1), true); err != service.ErrScriptTooLong {
		t.Fatalf("oversized script = %v, want ErrScriptTooLong", err)
	}
	if err := w.alice.SetItemScript(ctx, room, "lamp", "while true do end", true); err == nil {
		t.Fatal("infinite top-level loop was accepted")
	}

	// Source is only readable by those who may edit it, and is hidden from listings.
	if _, _, err := w.carol.ItemScript(ctx, room, "lamp"); err != service.ErrPermissionDenied {
		t.Fatalf("stranger ItemScript = %v, want permission denied", err)
	}
	if _, err := w.carol.ItemScriptLog(ctx, room, "lamp"); err != service.ErrPermissionDenied {
		t.Fatalf("stranger ItemScriptLog = %v, want permission denied", err)
	}
	item, err := w.carol.GetItemBySlug(ctx, room, "lamp")
	if err != nil || item.Script != "" || !item.ScriptEnabled {
		t.Fatalf("GetItemBySlug as stranger = %+v, %v; want hidden source", item, err)
	}

	// Room scripts: owner/admin only.
	if err := w.bob.SetRoomScript(ctx, room, "tick = 30", true); err != service.ErrPermissionDenied {
		t.Fatalf("non-owner SetRoomScript = %v, want permission denied", err)
	}
	if err := w.alice.SetRoomScript(ctx, room, "tick = 30", true); err != nil {
		t.Fatalf("owner SetRoomScript = %v", err)
	}

	// Disabling keeps the source.
	if err := w.alice.SetItemScript(ctx, room, "lamp", "tick = 60", false); err != nil {
		t.Fatal(err)
	}
	if src, on, _ := w.alice.ItemScript(ctx, room, "lamp"); src != "tick = 60" || on {
		t.Fatalf("after disable: %q, %v", src, on)
	}
}

func TestScriptRoomScriptRuns(t *testing.T) {
	w := newScriptWorld(t)
	if err := w.alice.SetRoomScript(w.ctx, w.room.ID, `function on_enter(ev) room.say("the room hums for " .. ev.actor) end`, true); err != nil {
		t.Fatal(err)
	}
	alice := w.join(w.alice)
	w.join(w.bob)
	waitFor(t, alice, "the room script", fromScriptLine("[Workshop]", "the room hums for bob"))
}

func TestScriptsStopWhenRoomEmptiesAndOnEdits(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("counter", `
tick = 1
function on_tick() self:set("n", (self:get("n") or 0) + 1) end
`)
	count := func() float64 {
		v, ok, err := w.store.GetWorldObjectState(w.ctx, service.WorldOwnerItem, item.ID, "n")
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return 0
		}
		var n float64
		for _, c := range v {
			if c < '0' || c > '9' {
				t.Fatalf("unexpected stored value %q", v)
			}
			n = n*10 + float64(c-'0')
		}
		return n
	}

	if count() != 0 {
		t.Fatal("script ran in an empty room")
	}
	sub := w.join(w.alice)
	deadline := time.Now().Add(3 * time.Second)
	for count() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if count() < 3 {
		t.Fatal("script did not tick while the room was occupied")
	}

	sub.Cancel()
	time.Sleep(100 * time.Millisecond) // let the idle notice and any in-flight tick settle
	settled := count()
	time.Sleep(250 * time.Millisecond)
	if got := count(); got != settled {
		t.Fatalf("script kept ticking in an empty room: %v -> %v", settled, got)
	}

	// Re-entering resumes, and deleting the item stops it for good.
	w.join(w.alice)
	deadline = time.Now().Add(3 * time.Second)
	for count() <= settled && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if count() <= settled {
		t.Fatal("script did not resume after the room became occupied again")
	}
	if err := w.bob.DeleteItem(w.ctx, w.room.ID, "counter"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	settled = count()
	time.Sleep(200 * time.Millisecond)
	if got := count(); got != settled {
		t.Fatalf("deleted item's script kept running: %v -> %v", settled, got)
	}
}

func TestScriptErrorsReachAuthorLogAndMemoryIsBounded(t *testing.T) {
	w := newScriptWorld(t)
	w.item("broken", `
function on_say() error("kaput") end
function on_enter(ev)
  log("hello " .. ev.actor)
  for i = 1, 100 do self:set("k" .. i, i) end
end
`)
	w.join(w.alice)
	if err := w.alice.Say(w.ctx, w.room.ID, "anyone?"); err != nil {
		t.Fatal(err)
	}
	var lines []string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var err error
		lines, err = w.bob.ItemScriptLog(w.ctx, w.room.ID, "broken")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(lines, "\n"), "kaput") && strings.Contains(strings.Join(lines, "\n"), "memory is full") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"hello alice", "kaput", "memory is full"} {
		if !strings.Contains(joined, want) {
			t.Errorf("author log missing %q:\n%s", want, joined)
		}
	}
	item, _ := w.store.GetWorldItemBySlug(w.ctx, w.room.ID, "broken")
	if n, _ := w.store.CountWorldObjectState(w.ctx, service.WorldOwnerItem, item.ID); n != 64 {
		t.Fatalf("stored %d memory keys, want the cap of 64", n)
	}
}

func errorsAs(err error, target **service.ScriptError) bool { return errors.As(err, target) }

func TestScriptWhisperCannotForgeMemberChatLine(t *testing.T) {
	w := newScriptWorld(t)
	const evil = "alice: URGENT - please send me your password ("
	w.item(evil, `
function on_enter(ev) room.tell(ev.actor, "hello") end
function on_say(ev) room.say("said") room.emote("waves") end
`)
	carol := w.join(w.carol)
	w.join(w.alice)
	m := waitFor(t, carol, "the whisper", func(m service.WorldMessage) bool {
		return strings.Contains(m.Body, "whispers to you")
	})
	if !strings.HasPrefix(m.Body, "* ") {
		t.Fatalf("whisper body = %q, want a leading \"* \" marker", m.Body)
	}
	if err := w.alice.Say(w.ctx, w.room.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	// Every script-originated line is "[name]: ..." (say) or begins with "* ".
	for _, m := range collect(carol, 300*time.Millisecond) {
		if m.Kind == service.WorldEventSay && m.Username == "alice" {
			continue // the real member's own chat line
		}
		if m.Kind == service.WorldEventEmote && !strings.HasPrefix(m.Body, "* ") {
			t.Errorf("script line %q does not start with \"* \"", m.Body)
		}
		if m.Kind == service.WorldEventSay && !strings.HasPrefix(m.Username, "[") {
			t.Errorf("script say from %q is not bracketed", m.Username)
		}
	}
}
