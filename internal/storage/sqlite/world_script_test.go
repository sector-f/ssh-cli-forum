package sqlite

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/clock"
	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// scriptWorld is a real store + hub + script runtime driven by a fake clock:
// nothing time-driven (script ticks, output and budget refills) happens until a
// test calls advance.
type scriptWorld struct {
	t     *testing.T
	store *Store
	world *service.WorldService
	clock *clock.Fake // nil if the test installed its own clock through tweak
	ctx   context.Context
	room  service.WorldRoom
	// sessions: alice owns the room, bob and carol are ordinary members.
	alice, bob, carol *service.WorldSession
}

func newScriptWorld(t *testing.T) *scriptWorld {
	t.Helper()
	return newScriptWorldWith(t, nil)
}

// newScriptWorldWith is newScriptWorld with the runtime config adjusted by tweak.
func newScriptWorldWith(t *testing.T, tweak func(*service.WorldScriptConfig)) *scriptWorld {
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
	fake := clock.NewFake(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	cfg := service.WorldScriptConfig{
		Timeout: 500 * time.Millisecond,
		MinTick: time.Second, // so that `tick = 1` means once per fake second
		Clock:   fake,
	}
	if tweak != nil {
		tweak(&cfg)
	}
	world := service.NewWorldServiceWithConfig(store, store, cfg)
	t.Cleanup(world.Close)
	w := &scriptWorld{t: t, store: store, world: world, ctx: ctx,
		alice: world.NewSession(1), bob: world.NewSession(2), carol: world.NewSession(3)}
	w.clock, _ = cfg.Clock.(*clock.Fake)
	w.room, err = w.alice.CreateRoom(ctx, "Workshop", "A room.")
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// advance moves the fake clock forward by d and waits for the runtime to finish
// everything that did. The sync before the step makes sure that anything the
// test sent earlier (a room activation, a reload) was handled while the clock
// still read what the test saw, so a freshly loaded script schedules its first
// tick from the time the test expects.
func (w *scriptWorld) advance(d time.Duration) {
	w.t.Helper()
	w.sync()
	w.clock.Advance(d)
	w.sync()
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

// sync blocks until the script runtime has handled everything sent so far. See
// service.WorldService.Sync for the guarantee.
func (w *scriptWorld) sync() {
	w.t.Helper()
	syncWorld(w.t, w.ctx, w.world)
}

func syncWorld(t *testing.T, ctx context.Context, world *service.WorldService) {
	t.Helper()
	if err := world.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}
}

// drain returns, without blocking, everything currently queued on sub. After a
// sync, that is everything the runtime produced for sub so far.
func drain(sub service.WorldSubscription) []service.WorldMessage {
	var got []service.WorldMessage
	for {
		select {
		case m, ok := <-sub.Events:
			if !ok {
				return got
			}
			got = append(got, m)
		default:
			return got
		}
	}
}

// mustFind returns the first message in msgs satisfying match, or fails.
func mustFind(t *testing.T, msgs []service.WorldMessage, what string, match func(service.WorldMessage) bool) service.WorldMessage {
	t.Helper()
	for _, m := range msgs {
		if match(m) {
			return m
		}
	}
	t.Fatalf("did not receive %s; got %+v", what, msgs)
	return service.WorldMessage{}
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
	w.advance(time.Second) // one tick: the parrot repeats what it heard
	mustFind(t, drain(alice), "the parrot to repeat the phrase", fromScriptLine("[parrot]", "squawk"))

	// It must not hear itself and repeat forever: a minute of ticks later it has
	// said nothing more.
	w.advance(time.Minute)
	if got := scriptLines(drain(alice), "parrot"); len(got) != 0 {
		t.Fatalf("parrot produced %d further lines, want none: %q", len(got), got)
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
	w.sync()
	mustFind(t, drain(alice), "the greeting for bob", fromScriptLine("[greeter]", "welcome bob"))
	bob.Cancel()
	w.sync()
	m := mustFind(t, drain(alice), "the goodbye emote", func(m service.WorldMessage) bool { return m.Kind == service.WorldEventEmote })
	if m.Body != "* greeter waves goodbye to bob" {
		t.Fatalf("emote body = %q", m.Body)
	}
}

// Lines a script produces are stamped by the runtime's clock, not the machine's.
func TestScriptOutputIsTimestampedByTheRuntimeClock(t *testing.T) {
	w := newScriptWorld(t)
	w.item("greeter", `function on_enter(ev) room.say("welcome " .. ev.actor) end`)
	alice := w.join(w.alice)
	w.advance(90 * time.Minute)
	w.join(w.bob)
	w.sync()
	m := mustFind(t, drain(alice), "the greeting for bob", fromScriptLine("[greeter]", "welcome bob"))
	if !m.Timestamp.Equal(w.clock.Now()) {
		t.Fatalf("script line stamped %v, want the fake clock's %v", m.Timestamp, w.clock.Now())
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
	mustFind(t, drain(alice), "the sign confirmation", fromScriptLine("[guestbook]", "signed by alice"))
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
	// The default throttle: a burst of 5 and a refill of one line per 5 seconds,
	// far slower than this test, so exactly the burst gets through.
	w := newScriptWorld(t)
	w.item("spammer", `
tick = 1
function on_tick() for i = 1, 100 do room.say("spam") end end
`)
	alice := w.join(w.alice)
	for i := 0; i < 4; i++ { // four ticks in four seconds: well inside the 5s refill
		w.advance(time.Second)
	}
	// 5 per handler (the first tick), and none from the later ticks: the bucket's
	// burst of 5 is spent and has earned back less than one token.
	if got := scriptLines(drain(alice), "spammer"); len(got) != 5 {
		t.Fatalf("spammer produced %d lines, want exactly 5: %q", len(got), got)
	}
}

// scriptLines returns the bodies of the lines the named script spoke or emoted.
func scriptLines(msgs []service.WorldMessage, name string) []string {
	var out []string
	for _, m := range msgs {
		if m.Username == "["+name+"]" || m.Username == name {
			out = append(out, m.Body)
		}
	}
	return out
}

// A handler is capped at 5 calls, and across handlers the bucket's burst caps
// the total; everything beyond is dropped, never queued for later.
func TestScriptOutputBurstIsEnforcedAcrossEvents(t *testing.T) {
	w := newScriptWorldWith(t, func(c *service.WorldScriptConfig) {
		c.OutputBurst = 7
		c.OutputInterval = time.Hour // no refill during the test
	})
	w.item("chatty", `function on_say(ev) for i = 1, 20 do room.say("line " .. i) end end`)
	alice := w.join(w.alice)

	w.say("one")
	w.sync()
	if got := scriptLines(drain(alice), "chatty"); len(got) != 5 {
		t.Fatalf("first event produced %d lines, want the per-handler cap of 5: %q", len(got), got)
	}
	w.say("two")
	w.say("three")
	w.sync()
	got := scriptLines(drain(alice), "chatty")
	if len(got) != 2 {
		t.Fatalf("later events produced %d lines, want the 2 left in a burst of 7: %q", len(got), got)
	}
	// Dropped means gone: the run loop is idle now, and nothing more is coming.
	w.sync()
	if late := scriptLines(drain(alice), "chatty"); len(late) != 0 {
		t.Fatalf("throttled lines were delivered late: %q", late)
	}
	log := w.scriptLog("chatty")
	if n := strings.Count(log, "output throttled"); n != 1 {
		t.Fatalf("log mentions the throttle %d times, want exactly once:\n%s", n, log)
	}
	if !strings.Contains(log, "once every 1h0m0s (burst 7)") {
		t.Fatalf("log does not explain the rule:\n%s", log)
	}
}

func TestScriptOutputTellSharesTheBucketAndRefills(t *testing.T) {
	w := newScriptWorldWith(t, func(c *service.WorldScriptConfig) {
		c.OutputBurst = 3
		c.OutputInterval = 300 * time.Millisecond
	})
	w.item("whisperer", `function on_say(ev)
  room.say("a")
  room.tell(ev.actor, "b")
  room.emote("c")
  room.tell(ev.actor, "d")
end`)
	alice := w.join(w.alice)
	w.say("hi")
	w.sync()
	// alice is the actor: she sees a, the whisper b and the emote c, but d is dropped.
	got := scriptLines(drain(alice), "whisperer")
	if len(got) != 3 {
		t.Fatalf("got %q, want exactly three lines (say, tell, emote)", got)
	}
	for _, line := range got {
		if strings.HasSuffix(line, "whispers to you: d") {
			t.Fatalf("the fourth line was delivered: %q", got)
		}
	}
	// The bucket refills with time: one token per 300ms, to the millisecond.
	w.advance(299 * time.Millisecond)
	w.say("early")
	w.sync()
	if got := scriptLines(drain(alice), "whisperer"); len(got) != 0 {
		t.Fatalf("the object spoke %q after 299ms, before a token was earned", got)
	}
	w.advance(time.Millisecond)
	w.say("again")
	w.sync()
	if got := scriptLines(drain(alice), "whisperer"); len(got) != 1 || got[0] != "a" {
		t.Fatalf("after 300ms the object said %q, want exactly its first line", got)
	}
}

// The documented guestbook answers an examine with ONE line, because every
// line costs a token from the item's output bucket.
func TestScriptGuestbookExampleSendsOneLine(t *testing.T) {
	w := newScriptWorld(t)
	w.item("guestbook", `
verbs = {
  sign = function(ev)
    local entries = self:get("entries") or {}
    table.insert(entries, { who = ev.actor, note = table.concat(ev.args, " ") })
    while #entries > 100 do table.remove(entries, 1) end
    self:set("entries", entries)
  end,
}

function on_examine(ev)
  local entries = self:get("entries") or {}
  if #entries == 0 then
    room.tell(ev.actor, "The guestbook is blank. Be the first to `+"`sign`"+` it.")
    return
  end
  local parts = {}
  for i = math.max(1, #entries - 2), #entries do
    parts[#parts + 1] = ("%s: %s"):format(entries[i].who, entries[i].note)
  end
  local line = "Latest entries - " .. table.concat(parts, " | ")
  room.tell(ev.actor, line:sub(1, 900))
end
`)
	alice := w.join(w.alice)
	for i := 1; i <= 6; i++ {
		if err := w.alice.UseItem(w.ctx, w.room.ID, "guestbook", "sign", []string{fmt.Sprintf("note%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.alice.ExamineItem(w.ctx, w.room.ID, "guestbook"); err != nil {
		t.Fatal(err)
	}
	w.sync() // ExamineItem only queues the event
	got := scriptLines(drain(alice), "guestbook")
	want := "* guestbook whispers to you: Latest entries - alice: note4 | alice: note5 | alice: note6"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("examine produced %q, want exactly [%q]", got, want)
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
	w.sync()
	mustFind(t, drain(alice), "the room script", fromScriptLine("[Workshop]", "the room hums for bob"))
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

	w.advance(time.Minute)
	if count() != 0 {
		t.Fatal("script ran in an empty room")
	}
	sub := w.join(w.alice)
	w.advance(3 * time.Second)
	if got := count(); got != 3 {
		t.Fatalf("script ticked %v times in 3 seconds, want 3", got)
	}

	sub.Cancel()
	w.sync() // the idle notice has been handled
	w.advance(time.Minute)
	if got := count(); got != 3 {
		t.Fatalf("script kept ticking in an empty room: 3 -> %v", got)
	}

	// Re-entering resumes, and deleting the item stops it for good.
	w.join(w.alice)
	w.advance(2 * time.Second)
	if got := count(); got != 5 {
		t.Fatalf("script did not resume after the room became occupied again: %v ticks, want 5", got)
	}
	if err := w.bob.DeleteItem(w.ctx, w.room.ID, "counter"); err != nil {
		t.Fatal(err)
	}
	w.sync()           // the reload has been handled
	settled := count() // deleting the item cleared its memory; a running script would write it again
	w.advance(time.Minute)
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
	w.sync()
	lines, err := w.bob.ItemScriptLog(w.ctx, w.room.ID, "broken")
	if err != nil {
		t.Fatal(err)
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
	w.sync()
	m := mustFind(t, drain(carol), "the whisper", func(m service.WorldMessage) bool {
		return strings.Contains(m.Body, "whispers to you")
	})
	if !strings.HasPrefix(m.Body, "* ") {
		t.Fatalf("whisper body = %q, want a leading \"* \" marker", m.Body)
	}
	if err := w.alice.Say(w.ctx, w.room.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	w.sync()
	// Every script-originated line is "[name]: ..." (say) or begins with "* ".
	for _, m := range drain(carol) {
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

func (w *scriptWorld) scriptLog(slug string) string {
	w.t.Helper()
	lines, err := w.bob.ItemScriptLog(w.ctx, w.room.ID, slug)
	if err != nil {
		w.t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// requireDisabled syncs and fails unless the item's script has been switched off.
func (w *scriptWorld) requireDisabled(slug string) {
	w.t.Helper()
	w.sync()
	if on, _ := w.scriptEnabled(slug); on {
		w.t.Fatalf("%s is still enabled; log:\n%s", slug, w.scriptLog(slug))
	}
}

// scriptEnabled reports the stored enabled flag and source of an item.
func (w *scriptWorld) scriptEnabled(slug string) (bool, string) {
	w.t.Helper()
	item, err := w.store.GetWorldItemBySlug(w.ctx, w.room.ID, slug)
	if err != nil {
		w.t.Fatal(err)
	}
	return item.ScriptEnabled, item.Script
}

func (w *scriptWorld) counter(item service.WorldItem, key string) int {
	w.t.Helper()
	v, ok, err := w.store.GetWorldObjectState(w.ctx, service.WorldOwnerItem, item.ID, key)
	if err != nil {
		w.t.Fatal(err)
	}
	if !ok {
		return 0
	}
	n := 0
	for _, c := range v {
		n = n*10 + int(c-'0')
	}
	return n
}

func (w *scriptWorld) say(text string) {
	w.t.Helper()
	if err := w.alice.Say(w.ctx, w.room.ID, text); err != nil {
		w.t.Fatal(err)
	}
}

func TestScriptThatAlwaysTimesOutIsDisabledAndStaysOff(t *testing.T) {
	w := newScriptWorldWith(t, func(c *service.WorldScriptConfig) {
		c.MaxConsecutiveTimeouts = 3
		c.Timeout = 20 * time.Millisecond
	})
	const src = `
function on_say(ev)
  self:set("calls", (self:get("calls") or 0) + 1)
  while true do end
end
`
	item := w.item("flaky", src)
	sub := w.join(w.alice)
	for i := 0; i < 3; i++ {
		w.say("hello")
	}
	w.requireDisabled("flaky")
	if !strings.Contains(w.scriptLog("flaky"), "disabled automatically after 3 consecutive timeouts") {
		t.Fatalf("log does not explain the shutdown:\n%s", w.scriptLog("flaky"))
	}
	if on, source := w.scriptEnabled("flaky"); on || source != src {
		t.Fatalf("stored enabled=%v, source kept=%v; want disabled with the source untouched", on, source == src)
	}

	// It no longer reacts, even to a burst of events.
	calls := w.counter(item, "calls")
	if calls != 3 {
		t.Fatalf("handler ran %d times before the breaker, want 3", calls)
	}
	for i := 0; i < 5; i++ {
		w.say("again")
	}
	w.say("flush")
	w.sync()
	if got := w.counter(item, "calls"); got != calls {
		t.Fatalf("disabled script kept running: %d -> %d calls", calls, got)
	}

	// Leaving and re-entering the room reloads it; the script stays off because
	// the database says so.
	sub.Cancel()
	w.sync()
	w.join(w.alice)
	w.say("anyone?")
	w.sync()
	if got := w.counter(item, "calls"); got != calls {
		t.Fatalf("script came back after the room reactivated: %d -> %d calls", calls, got)
	}
	if src, on, err := w.bob.ItemScript(w.ctx, w.room.ID, "flaky"); err != nil || on || src == "" {
		t.Fatalf("ItemScript = %q, %v, %v", src, on, err)
	}

	// Saving again re-enables it with a fresh failure count.
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "flaky", src, true); err != nil {
		t.Fatal(err)
	}
	w.say("back")
	w.sync()
	if got := w.counter(item, "calls"); got != calls+1 {
		t.Fatalf("re-enabled script ran %d more times, want 1", got-calls)
	}
}

func TestScriptTimeoutsTripTheBreaker(t *testing.T) {
	w := newScriptWorldWith(t, func(c *service.WorldScriptConfig) {
		c.MaxConsecutiveTimeouts = 2
		c.Timeout = 20 * time.Millisecond
	})
	w.item("spinner", `function on_say() while true do end end`)
	w.join(w.alice)
	w.say("one")
	w.say("two")
	w.requireDisabled("spinner")
	if !strings.Contains(w.scriptLog("spinner"), "disabled automatically after 2 consecutive timeouts") {
		t.Fatalf("log:\n%s", w.scriptLog("spinner"))
	}
}

func TestScriptThatFailsOnlySometimesIsNeverDisabled(t *testing.T) {
	w := newScriptWorldWith(t, func(c *service.WorldScriptConfig) { c.MaxConsecutiveTimeouts = 2 })
	item := w.item("moody", `
function on_say(ev)
  self:set("calls", (self:get("calls") or 0) + 1)
  if ev.text == "bad" then error("no") end
end
verbs = {
  boom = function() error("verb failed") end,
  fine = function() self:set("fine", (self:get("fine") or 0) + 1) end,
}
`)
	w.join(w.alice)
	for i := 0; i < 6; i++ {
		w.say("bad")
		w.say("good")
	}
	w.sync()
	if got := w.counter(item, "calls"); got != 12 {
		t.Fatalf("handled %d of 12 events", got)
	}
	for i := 0; i < 4; i++ {
		if err := w.alice.UseItem(w.ctx, w.room.ID, "moody", "boom", nil); err != service.ErrScriptFailed {
			t.Fatalf("boom = %v, want ErrScriptFailed", err)
		}
		if err := w.alice.UseItem(w.ctx, w.room.ID, "moody", "fine", nil); err != nil {
			t.Fatalf("fine = %v", err)
		}
	}
	if on, _ := w.scriptEnabled("moody"); !on {
		t.Fatalf("alternating failures disabled the script:\n%s", w.scriptLog("moody"))
	}
	if strings.Contains(w.scriptLog("moody"), "disabled automatically") {
		t.Fatalf("log claims a shutdown:\n%s", w.scriptLog("moody"))
	}
}

func TestScriptThatHoardsMemoryIsDisabledImmediately(t *testing.T) {
	w := newScriptWorldWith(t, func(c *service.WorldScriptConfig) {
		c.MaxStateBytes = 64 << 10
		c.MaxConsecutiveTimeouts = 100
	})
	w.item("hoarder", `
local hoard = {}
function on_say()
  for i = 1, 1000 do hoard[#hoard+1] = ("x"):rep(100) end
end
verbs = { noop = function() end }
`)
	w.join(w.alice)
	w.say("fill up")
	w.requireDisabled("hoarder")
	if !strings.Contains(w.scriptLog("hoarder"), "exceeded memory limits") {
		t.Fatalf("log:\n%s", w.scriptLog("hoarder"))
	}
	if err := w.alice.UseItem(w.ctx, w.room.ID, "hoarder", "noop", nil); err != service.ErrItemNotScripted {
		t.Fatalf("UseItem on a disabled script = %v, want ErrItemNotScripted", err)
	}
	if verbs, err := w.alice.ItemVerbs(w.ctx, w.room.ID, "hoarder"); err != nil || len(verbs) != 0 {
		t.Fatalf("ItemVerbs on a disabled script = %v, %v", verbs, err)
	}
}

func TestRoomScriptBreakerPersists(t *testing.T) {
	w := newScriptWorldWith(t, func(c *service.WorldScriptConfig) {
		c.MaxConsecutiveTimeouts = 1
		c.Timeout = 20 * time.Millisecond
	})
	if err := w.alice.SetRoomScript(w.ctx, w.room.ID, `function on_say() while true do end end`, true); err != nil {
		t.Fatal(err)
	}
	w.join(w.alice)
	w.say("hi")
	w.sync()
	room, err := w.store.GetWorldRoomByID(w.ctx, w.room.ID)
	if err != nil || room.ScriptEnabled || room.Script == "" {
		t.Fatalf("room after the breaker = enabled %v, script kept %v, err %v; want disabled with the source kept", room.ScriptEnabled, room.Script != "", err)
	}
}

func TestScriptedItemCaps(t *testing.T) {
	w := newScriptWorldWith(t, func(c *service.WorldScriptConfig) {
		c.MaxScriptedItemsPerRoom = 3
		c.MaxScriptedItemsPerMember = 5
	})
	ctx := w.ctx
	attic, err := w.alice.CreateRoom(ctx, "Attic", "Dusty.")
	if err != nil {
		t.Fatal(err)
	}
	const src = "x = 1"
	place := func(s *service.WorldSession, roomID int, name string) {
		t.Helper()
		if err := s.CreateItem(ctx, roomID, name, "Something."); err != nil {
			t.Fatal(err)
		}
	}
	program := func(s *service.WorldSession, roomID int, name string, enabled bool) error {
		return s.SetItemScript(ctx, roomID, service.Slugify(name), src, enabled)
	}

	// The room cap: three are fine, the fourth is refused.
	for _, name := range []string{"one", "two", "three", "four"} {
		place(w.bob, w.room.ID, name)
	}
	for _, name := range []string{"one", "two", "three"} {
		if err := program(w.bob, w.room.ID, name, true); err != nil {
			t.Fatalf("programming %s: %v", name, err)
		}
	}
	err = program(w.bob, w.room.ID, "four", true)
	if !errors.Is(err, service.ErrTooManyScripts) || !strings.Contains(err.Error(), "this room") {
		t.Fatalf("fourth scripted item in a room = %v, want ErrTooManyScripts naming the room limit", err)
	}
	// The room owner hits the same cap when programming someone else's item.
	if err := w.alice.SetItemScript(ctx, w.room.ID, "four", src, true); !errors.Is(err, service.ErrTooManyScripts) {
		t.Fatalf("owner programming a fourth item = %v", err)
	}

	// Re-saving an already enabled script works at the limit, as does saving a
	// disabled one without enabling it.
	if err := program(w.bob, w.room.ID, "one", true); err != nil {
		t.Fatalf("re-saving at the limit: %v", err)
	}
	if err := program(w.bob, w.room.ID, "four", false); err != nil {
		t.Fatalf("saving without enabling: %v", err)
	}
	// Disabling frees a slot.
	if err := program(w.bob, w.room.ID, "one", false); err != nil {
		t.Fatal(err)
	}
	if err := program(w.bob, w.room.ID, "four", true); err != nil {
		t.Fatalf("after freeing a slot: %v", err)
	}
	// ...and re-enabling the one that was switched off is now refused.
	if err := program(w.bob, w.room.ID, "one", true); !errors.Is(err, service.ErrTooManyScripts) {
		t.Fatalf("re-enabling over the limit = %v", err)
	}

	// Someone with no scripts is unaffected, even in the full room's neighbour,
	// and a different member in the full room is still blocked by the room cap.
	place(w.carol, attic.ID, "lamp")
	if err := w.carol.SetItemScript(ctx, attic.ID, "lamp", src, true); err != nil {
		t.Fatalf("member without scripts: %v", err)
	}
	place(w.carol, w.room.ID, "carols")
	if err := w.carol.SetItemScript(ctx, w.room.ID, "carols", src, true); !errors.Is(err, service.ErrTooManyScripts) {
		t.Fatalf("room cap for another member = %v", err)
	}

	// The per-member cap counts across rooms: bob has three in the workshop and
	// two in the attic, so a sixth in the cellar is refused.
	cellar, err := w.alice.CreateRoom(ctx, "Cellar", "Damp.")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		place(w.bob, attic.ID, name)
		if err := program(w.bob, attic.ID, name, true); err != nil {
			t.Fatalf("attic %s: %v", name, err)
		}
	}
	place(w.bob, cellar.ID, "c")
	err = program(w.bob, cellar.ID, "c", true)
	if !errors.Is(err, service.ErrTooManyScripts) || !strings.Contains(err.Error(), "across all rooms") {
		t.Fatalf("sixth scripted item = %v, want ErrTooManyScripts naming the per-member limit", err)
	}
	// Disabling any of them (in any room) frees a slot for the member.
	if err := program(w.bob, w.room.ID, "two", false); err != nil {
		t.Fatal(err)
	}
	if err := program(w.bob, cellar.ID, "c", true); err != nil {
		t.Fatalf("after freeing a member slot: %v", err)
	}
}

func TestScriptOnExamineTellsOnlyTheExaminer(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("guestbook", `
function on_examine(ev)
  self:set("looks", (self:get("looks") or 0) + 1)
  room.tell(ev.actor, "The book is open to a page signed " .. ev.actor)
end
`)
	alice := w.join(w.alice)
	bob := w.join(w.bob)

	got, err := w.alice.ExamineItem(w.ctx, w.room.ID, "guestbook")
	if err != nil || got.Name != "guestbook" || got.Description != "A scripted thing." || got.Script != "" {
		t.Fatalf("ExamineItem = %+v, %v; want the description with the source hidden", got, err)
	}
	w.sync() // ExamineItem only queues the event
	m := mustFind(t, drain(alice), "the examine whisper", func(m service.WorldMessage) bool {
		return strings.Contains(m.Body, "whispers to you")
	})
	if want := "* guestbook whispers to you: The book is open to a page signed alice"; m.Body != want {
		t.Fatalf("whisper = %q, want %q", m.Body, want)
	}
	for _, m := range drain(bob) {
		if strings.Contains(m.Body, "whispers to you") {
			t.Fatalf("bob overheard the whisper meant for alice: %q", m.Body)
		}
	}

	// Someone who is not in the room still reads the description, but does not
	// trigger the script.
	if got, err := w.carol.ExamineItem(w.ctx, w.room.ID, "guestbook"); err != nil || got.Description != "A scripted thing." {
		t.Fatalf("ExamineItem while absent = %+v, %v", got, err)
	}
	w.sync()
	if n := w.counter(item, "looks"); n != 1 {
		t.Fatalf("on_examine ran %d times, want exactly 1 (the absent examiner must not trigger it)", n)
	}

	// Plain items and unknown ones.
	if err := w.bob.CreateItem(w.ctx, w.room.ID, "rock", "Just a rock."); err != nil {
		t.Fatal(err)
	}
	if got, err := w.alice.ExamineItem(w.ctx, w.room.ID, "rock"); err != nil || got.Description != "Just a rock." {
		t.Fatalf("ExamineItem(plain) = %+v, %v", got, err)
	}
	if _, err := w.alice.ExamineItem(w.ctx, w.room.ID, "nothing"); err != service.ErrItemNotFound {
		t.Fatalf("ExamineItem(missing) = %v, want ErrItemNotFound", err)
	}
}

func TestScriptOutputThrottleSurvivesReload(t *testing.T) {
	w := newScriptWorldWith(t, func(c *service.WorldScriptConfig) { c.OutputBurst = 3 })
	const src = `function on_say(ev) room.say("echo " .. ev.text) end`
	w.item("echo", src)
	alice := w.join(w.alice)

	for i := 1; i <= 3; i++ {
		w.say(fmt.Sprintf("m%d", i))
		w.sync()
		mustFind(t, drain(alice), "echo", fromScriptLine("[echo]", fmt.Sprintf("echo m%d", i)))
	}
	// Re-saving reloads the room's scripts with fresh emitters; the object's
	// token bucket must not be refilled by it.
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "echo", src, true); err != nil {
		t.Fatal(err)
	}
	w.say("after reload")
	w.sync()
	for _, m := range drain(alice) {
		if m.Username == "[echo]" {
			t.Fatalf("object spoke again after a reload despite emptying its bucket: %q", m.Body)
		}
	}
	if !strings.Contains(w.scriptLog("echo"), "output throttled") {
		t.Fatalf("log does not mention the throttle:\n%s", w.scriptLog("echo"))
	}
}

// Chat text and verb arguments come from other members, so a script that does
// not validate its input must not be switchable off by them: plain Lua errors
// are logged but never count against the circuit breaker.
func TestBadInputFromAnotherMemberCannotDisableAnHonestScript(t *testing.T) {
	w := newScriptWorld(t)
	w.item("calc", `
verbs = { add = function(ev)
  local n = tonumber(ev.args[1]) + 1
  room.say("sum " .. n)
end }
`)
	carol := w.join(w.carol)
	for i := 0; i < 10; i++ {
		if err := w.carol.UseItem(w.ctx, w.room.ID, "calc", "add", nil); err != service.ErrScriptFailed {
			t.Fatalf("add without an argument = %v, want ErrScriptFailed", err)
		}
	}
	if on, _ := w.scriptEnabled("calc"); !on {
		t.Fatalf("bad input from another member disabled the script:\n%s", w.scriptLog("calc"))
	}
	if err := w.carol.UseItem(w.ctx, w.room.ID, "calc", "add", []string{"41"}); err != nil {
		t.Fatalf("add 41 after the bad calls = %v, want success", err)
	}
	mustFind(t, drain(carol), "the sum", fromScriptLine("[calc]", "sum 42"))
	log := w.scriptLog("calc")
	if strings.Count(log, "verb handler failed") < 10 {
		t.Fatalf("the author's log should show every error:\n%s", log)
	}
	if strings.Contains(log, "disabled automatically") {
		t.Fatalf("log claims a shutdown:\n%s", log)
	}
}

func TestScriptThatAlwaysRaisesPlainErrorsIsNeverDisabled(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("grumpy", `
function on_say(ev)
  self:set("calls", (self:get("calls") or 0) + 1)
  error("kaput")
end
`)
	w.join(w.alice)
	const events = 25
	for i := 0; i < events; i++ {
		w.say("hello")
	}
	w.sync()
	if got := w.counter(item, "calls"); got != events {
		t.Fatalf("handled %d of %d events", got, events)
	}
	if on, _ := w.scriptEnabled("grumpy"); !on {
		t.Fatalf("plain errors disabled the script:\n%s", w.scriptLog("grumpy"))
	}
	if strings.Contains(w.scriptLog("grumpy"), "disabled automatically") {
		t.Fatalf("log claims a shutdown:\n%s", w.scriptLog("grumpy"))
	}
}

// timeoutScript spins on "timeout", raises a plain error on "error" and
// succeeds on anything else, counting every event it sees first.
const timeoutScript = `
function on_say(ev)
  self:set("calls", (self:get("calls") or 0) + 1)
  if ev.text == "timeout" then while true do end end
  if ev.text == "error" then error("plain") end
end
`

func newTimeoutWorld(t *testing.T, limit int) *scriptWorld {
	return newScriptWorldWith(t, func(c *service.WorldScriptConfig) {
		c.MaxConsecutiveTimeouts = limit
		c.Timeout = 20 * time.Millisecond
	})
}

// sayAll sends the events and, once the runtime has handled them all, checks
// that the script saw exactly handled of them.
func (w *scriptWorld) sayAll(item service.WorldItem, handled int, texts ...string) {
	w.t.Helper()
	for _, text := range texts {
		w.say(text)
	}
	w.sync()
	if got := w.counter(item, "calls"); got != handled {
		w.t.Fatalf("the script handled %d events, want %d", got, handled)
	}
}

func TestConsecutiveTimeoutsTripAtExactlyTheLimit(t *testing.T) {
	w := newTimeoutWorld(t, 3)
	item := w.item("spinner", timeoutScript)
	w.join(w.alice)
	w.sayAll(item, 2, "timeout", "timeout")
	if on, _ := w.scriptEnabled("spinner"); !on {
		t.Fatalf("disabled after only 2 timeouts:\n%s", w.scriptLog("spinner"))
	}
	w.say("timeout")
	w.requireDisabled("spinner")
	if !strings.Contains(w.scriptLog("spinner"), "disabled automatically after 3 consecutive timeouts") {
		t.Fatalf("log does not explain the shutdown:\n%s", w.scriptLog("spinner"))
	}
	// The object receives no further events.
	for i := 0; i < 3; i++ {
		w.say("ok")
	}
	w.sync()
	if got := w.counter(item, "calls"); got != 3 {
		t.Fatalf("handler ran %d times, want 3 (no events after the trip)", got)
	}
}

func TestPlainErrorsBetweenTimeoutsNeitherResetNorAdvance(t *testing.T) {
	w := newTimeoutWorld(t, 3)
	item := w.item("mixed", timeoutScript)
	w.join(w.alice)
	// timeout, error, timeout, error: two timeouts, not tripped.
	w.sayAll(item, 4, "timeout", "error", "timeout", "error")
	if on, _ := w.scriptEnabled("mixed"); !on {
		t.Fatalf("plain errors advanced the count:\n%s", w.scriptLog("mixed"))
	}
	// ... and the third timeout trips it, so the errors did not reset the count.
	w.say("timeout")
	w.requireDisabled("mixed")
}

func TestSuccessBetweenTimeoutsResetsTheCount(t *testing.T) {
	w := newTimeoutWorld(t, 3)
	item := w.item("recovering", timeoutScript)
	w.join(w.alice)
	w.sayAll(item, 5, "timeout", "timeout", "ok", "timeout", "timeout")
	if on, _ := w.scriptEnabled("recovering"); !on {
		t.Fatalf("a success did not reset the count:\n%s", w.scriptLog("recovering"))
	}
	// Two more timeouts since the success: the next one is the third.
	w.say("timeout")
	w.requireDisabled("recovering")
}

// If the author saves a corrected script at nearly the moment the old one trips,
// the trip must not switch the new version off. The race is made deterministic
// by writing the new version straight into the database, bypassing the service
// layer so the runtime is not told to Reload: the old object keeps running, and
// the events that follow push it over the limit while the database already
// holds the newer source.
func TestTripDoesNotDisableANewerSavedVersion(t *testing.T) {
	w := newTimeoutWorld(t, 2)
	item := w.item("racer", timeoutScript)
	w.join(w.alice)
	// Room activation is queued: syncing guarantees the old version is live.
	w.sayAll(item, 1, "ok")
	const fixed = "function on_say() end\n-- fixed version"
	if _, err := w.store.db.ExecContext(w.ctx, "UPDATE world_items SET script = ?, script_enabled = 1 WHERE id = ?", fixed, item.ID); err != nil {
		t.Fatal(err)
	}
	w.say("timeout")
	w.say("timeout")
	w.sync()
	if !strings.Contains(w.scriptLog("racer"), "disabled automatically after 2 consecutive timeouts") {
		t.Fatalf("the old version did not trip:\n%s", w.scriptLog("racer"))
	}
	if on, source := w.scriptEnabled("racer"); !on || source != fixed {
		t.Fatalf("after the old version tripped: enabled=%v, source kept=%v; want the new version still enabled", on, source == fixed)
	}
}

func TestDisableScriptIsConditionalOnSource(t *testing.T) {
	w := newScriptWorld(t)
	const old, newer = "x = 1 -- old", "x = 2 -- newer"
	item := w.item("lamp", old)
	if err := w.alice.SetRoomScript(w.ctx, w.room.ID, old, true); err != nil {
		t.Fatal(err)
	}
	roomState := func() (bool, string) {
		t.Helper()
		room, err := w.store.GetWorldRoomByID(w.ctx, w.room.ID)
		if err != nil {
			t.Fatal(err)
		}
		return room.ScriptEnabled, room.Script
	}

	// A stale source leaves both rows enabled and untouched, and is not an error.
	if err := w.store.DisableWorldItemScript(w.ctx, item.ID, newer); err != nil {
		t.Fatalf("stale item disable = %v, want nil", err)
	}
	if err := w.store.DisableWorldRoomScript(w.ctx, w.room.ID, newer); err != nil {
		t.Fatalf("stale room disable = %v, want nil", err)
	}
	if on, src := w.scriptEnabled("lamp"); !on || src != old {
		t.Fatalf("item after a stale disable: enabled=%v source=%q", on, src)
	}
	if on, src := roomState(); !on || src != old {
		t.Fatalf("room after a stale disable: enabled=%v source=%q", on, src)
	}

	// A missing object is not an error either.
	if err := w.store.DisableWorldItemScript(w.ctx, item.ID+1000, old); err != nil {
		t.Fatalf("disable of a missing item = %v, want nil", err)
	}
	if err := w.store.DisableWorldRoomScript(w.ctx, w.room.ID+1000, old); err != nil {
		t.Fatalf("disable of a missing room = %v, want nil", err)
	}

	// The matching source clears the flag and keeps the source.
	if err := w.store.DisableWorldItemScript(w.ctx, item.ID, old); err != nil {
		t.Fatal(err)
	}
	if err := w.store.DisableWorldRoomScript(w.ctx, w.room.ID, old); err != nil {
		t.Fatal(err)
	}
	if on, src := w.scriptEnabled("lamp"); on || src != old {
		t.Fatalf("item after a matching disable: enabled=%v source=%q", on, src)
	}
	if on, src := roomState(); on || src != old {
		t.Fatalf("room after a matching disable: enabled=%v source=%q", on, src)
	}
}

// --- per-owner CPU budget ------------------------------------------------------

// itemAs places an item as owner (who becomes its creator, and so its budget
// owner) and programs it.
func (w *scriptWorld) itemAs(owner *service.WorldSession, name, source string) service.WorldItem {
	w.t.Helper()
	if err := owner.CreateItem(w.ctx, w.room.ID, name, "A scripted thing."); err != nil {
		w.t.Fatal(err)
	}
	if err := owner.SetItemScript(w.ctx, w.room.ID, service.Slugify(name), source, true); err != nil {
		w.t.Fatalf("SetItemScript(%s): %v", name, err)
	}
	item, err := w.store.GetWorldItemBySlug(w.ctx, w.room.ID, service.Slugify(name))
	if err != nil {
		w.t.Fatal(err)
	}
	return item
}

// itemLog is an item's script log, read as its creator.
func (w *scriptWorld) itemLog(owner *service.WorldSession, slug string) string {
	w.t.Helper()
	lines, err := owner.ItemScriptLog(w.ctx, w.room.ID, slug)
	if err != nil {
		w.t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// burner counts its runs in memory, then spends tens of milliseconds (a few
// hundred under -race) without ever approaching the handler timeout.
const burnerScript = `
function on_say(ev)
  self:set("n", (self:get("n") or 0) + 1)
  for i = 1, 1500000 do end
end
`

// budgetConfig shrinks the owner budget: a small burst that one burner run
// overspends, and a refill so slow that nothing is earned back during a test.
// The budget measures real elapsed time inside a handler, which a fake clock
// cannot show for a real Lua burner, so these end-to-end tests use the real
// clock (they never wait for it: only exhaustion is asserted here). The
// deterministic budget tests, including refills, are in package service.
func budgetConfig(c *service.WorldScriptConfig) {
	c.Clock = clock.Real{}
	c.Timeout = 5 * time.Second
	c.OwnerCPUBurst = 10 * time.Millisecond
	c.OwnerCPUPerSecond = time.Nanosecond
	c.OutputBurst = 1000 // keep the output throttle out of the way
	c.OutputInterval = time.Millisecond
}

// A member's scripts share one budget, and exhausting it must not hurt anyone
// else: other owners' scripts, including a cheap echo, keep running promptly.
func TestOwnerCPUBudgetIsolatesOwners(t *testing.T) {
	w := newScriptWorldWith(t, budgetConfig)
	// alice's four burners are individually harmless (well under the timeout).
	var burners []service.WorldItem
	for i := 1; i <= 4; i++ {
		burners = append(burners, w.itemAs(w.alice, fmt.Sprintf("burner%d", i), burnerScript))
	}
	carolBurner := w.itemAs(w.carol, "carol burner", burnerScript)
	w.itemAs(w.bob, "echo", `function on_say(ev) room.say("echo " .. ev.text) end`)
	carol := w.join(w.carol)

	const lines = 20
	for i := 1; i <= lines; i++ {
		if err := w.carol.Say(w.ctx, w.room.ID, fmt.Sprintf("line %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	// (2) B's echo answers every line despite A's burners.
	w.sync()
	heard := drain(carol)
	for i := 1; i <= lines; i++ {
		mustFind(t, heard, "the echo answering every line", fromScriptLine("[echo]", fmt.Sprintf("echo line %d", i)))
	}

	// (1) A's burners ran far fewer times than the 4*20 events they received.
	ran := func() int {
		n := 0
		for _, b := range burners {
			n += w.counter(b, "n")
		}
		return n
	}
	if n := ran(); n == 0 || n > lines {
		t.Fatalf("alice's burners ran %d times for %d events; want some, but far fewer than %d", n, lines*len(burners), lines*len(burners))
	}
	dropped := false
	for i := range burners {
		if strings.Contains(w.itemLog(w.alice, fmt.Sprintf("burner%d", i+1)), "owner CPU budget exhausted") {
			dropped = true
		}
	}
	if !dropped {
		t.Fatal("no burner's log says its events were dropped for lack of budget")
	}
	for i := range burners {
		if on, _ := w.scriptEnabled(fmt.Sprintf("burner%d", i+1)); !on {
			t.Fatalf("burner%d was disabled: dropped events must not count as failures", i+1)
		}
	}
	// (4) carol is a different owner with her own budget: her burner ran too.
	if n := w.counter(carolBurner, "n"); n == 0 {
		t.Fatal("carol's script never ran: owners share a budget")
	}
	// (5) the light echo, within its owner's budget, was never throttled.
	if log := w.itemLog(w.bob, "echo"); strings.Contains(log, "budget") {
		t.Fatalf("a script within budget was throttled:\n%s", log)
	}
}

func TestUseItemIsBusyWhileOwnerIsOverspent(t *testing.T) {
	w := newScriptWorldWith(t, budgetConfig)
	w.itemAs(w.bob, "gadget", burnerScript+`
verbs = { poke = function(ev) self:set("poked", (self:get("poked") or 0) + 1) end }
`)
	gadget, err := w.store.GetWorldItemBySlug(w.ctx, w.room.ID, "gadget")
	if err != nil {
		t.Fatal(err)
	}
	w.join(w.alice)
	// One chat line overspends bob's budget. The event queues ahead of the verb
	// request, so by the time the verb is looked at, the handler has run.
	w.say("heat up")
	err = w.alice.UseItem(w.ctx, w.room.ID, "gadget", "poke", nil)
	if err != service.ErrScriptBusy {
		t.Fatalf("UseItem while the owner is overspent = %v, want ErrScriptBusy", err)
	}
	if n := w.counter(gadget, "poked"); n != 0 {
		t.Fatalf("the verb ran %d times despite the busy error", n)
	}
}

// Time spent loading a script is charged too: a script that is expensive at
// load starves its own owner's events rather than being free.
func TestExpensiveLoadIsChargedToTheOwner(t *testing.T) {
	w := newScriptWorldWith(t, budgetConfig)
	item := w.itemAs(w.bob, "slowstart", `
for i = 1, 1500000 do end
function on_say(ev) self:set("n", (self:get("n") or 0) + 1) end
`)
	w.join(w.alice) // activating the room loads the script, overspending bob
	w.say("too soon")
	w.sync()
	if n := w.counter(item, "n"); n != 0 {
		t.Fatalf("the handler ran %d times right after an expensive load; the event should have been dropped", n)
	}
	if !strings.Contains(w.itemLog(w.bob, "slowstart"), "owner CPU budget exhausted") {
		t.Fatalf("the first event after an expensive load was not dropped:\n%s", w.itemLog(w.bob, "slowstart"))
	}
}

// --- Sync -------------------------------------------------------------------

// Everything sent before Sync has been handled when it returns: the counter is
// exact, with no waiting.
func TestSyncReturnsOnlyAfterEarlierEventsWereHandled(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("counter", `function on_say() self:set("n", (self:get("n") or 0) + 1) end`)
	w.join(w.alice)
	const n = 40
	for i := 0; i < n; i++ {
		w.say("tick")
		if i%10 == 9 {
			w.sync()
			if got := w.counter(item, "n"); got != i+1 {
				t.Fatalf("after %d events and a sync the handler had run %d times", i+1, got)
			}
		}
	}
	w.sync()
	if got := w.counter(item, "n"); got != n {
		t.Fatalf("handler ran %d times, want %d", got, n)
	}
}

func TestSyncAfterCloseReportsTheRuntimeStopped(t *testing.T) {
	w := newScriptWorld(t)
	w.sync()
	w.world.Close()
	for i := 0; i < 20; i++ { // the inbox may still have room: it must never "succeed"
		if err := w.world.Sync(w.ctx); !errors.Is(err, service.ErrScriptRuntimeStopped) {
			t.Fatalf("Sync after Close = %v, want ErrScriptRuntimeStopped", err)
		}
	}
}

func TestSyncHonoursItsContext(t *testing.T) {
	w := newScriptWorld(t)
	ctx, cancel := context.WithCancel(w.ctx)
	cancel()
	if err := w.world.Sync(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("Sync with a cancelled context = %v", err)
	}
}

func TestSyncIsSafeFromManyGoroutines(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("counter", `function on_say() self:set("n", (self:get("n") or 0) + 1) end`)
	w.join(w.alice)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if err := w.world.Sync(w.ctx); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	for i := 0; i < 50; i++ {
		w.say("tick")
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("Sync from a goroutine: %v", err)
	}
	w.sync()
	if got := w.counter(item, "n"); got != 50 {
		t.Fatalf("handler ran %d times, want 50", got)
	}
}
