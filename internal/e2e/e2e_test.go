package e2e

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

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

const counterScript = `tick = 1  function on_tick() self:set("n", (self:get("n") or 0) + 1) end`

const guestbookScript = `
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
    room.tell(ev.actor, "The guestbook is blank.")
    return
  end
  local parts = {}
  for i = math.max(1, #entries - 2), #entries do
    parts[#parts + 1] = ("%s: %s"):format(entries[i].who, entries[i].note)
  end
  room.tell(ev.actor, ("Latest entries - " .. table.concat(parts, " | ")):sub(1, 900))
end
`

// 1. Real Lua, real memory in SQLite, the hub and the clock: a parrot hears,
// remembers and repeats on its tick, and never hears itself.
func TestParrotHearsRemembersAndRepliesOnTick(t *testing.T) {
	w := newWorld(t)
	w.item("parrot", parrotScript)
	alice := w.join(w.alice)
	w.join(w.bob)

	w.say(w.bob, "squawk")
	w.advance(time.Second)
	mustFind(t, drain(alice), "the parrot to repeat the phrase", fromScriptLine("[parrot]", "squawk"))

	w.advance(time.Minute)
	if got := scriptLines(drain(alice), "parrot"); len(got) != 0 {
		t.Fatalf("parrot produced %d further lines, want none: %q", len(got), got)
	}
}

// 2. Verbs end to end: the verb list is stored when the script is saved and is what
// is advertised and checked; use runs the real handler; examine answers the
// examiner alone with what the script remembered.
func TestVerbsAndTheGuestbookExample(t *testing.T) {
	w := newWorld(t)
	w.item("guestbook", guestbookScript)

	// Discoverable while nobody is in the room, from the stored list.
	verbs, err := w.carol.ItemVerbs(w.ctx, w.room.ID, "guestbook")
	if err != nil || len(verbs) != 1 || verbs[0] != "sign" {
		t.Fatalf("ItemVerbs = %v, %v", verbs, err)
	}
	if stored := w.stored("guestbook"); !stored.VerbsKnown || len(stored.Verbs) != 1 || stored.Verbs[0] != "sign" {
		t.Fatalf("stored verbs = %+v", stored)
	}
	if err := w.alice.UseItem(w.ctx, w.room.ID, "guestbook", "sign", []string{"hi"}); err != service.ErrPermissionDenied {
		t.Fatalf("UseItem while not present = %v", err)
	}

	alice, carol := w.join(w.alice), w.join(w.carol)
	for _, bad := range []struct {
		verb string
		args []string
		want error
	}{{"dance", nil, service.ErrVerbUnknown}, {"sign", []string{"bad\x1b[2Jarg"}, service.ErrVerbInvalid}} {
		if err := w.alice.UseItem(w.ctx, w.room.ID, "guestbook", bad.verb, bad.args); err != bad.want {
			t.Fatalf("UseItem(%q, %q) = %v, want %v", bad.verb, bad.args, err, bad.want)
		}
	}
	for i := 1; i <= 6; i++ {
		if err := w.alice.UseItem(w.ctx, w.room.ID, "guestbook", "sign", []string{fmt.Sprintf("note%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	drain(alice)
	drain(carol)
	if _, err := w.alice.ExamineItem(w.ctx, w.room.ID, "guestbook"); err != nil {
		t.Fatal(err)
	}
	w.sync() // UseItem and ExamineItem only queue
	got := scriptLines(drain(alice), "guestbook")
	want := "* guestbook whispers to you: Latest entries - alice: note4 | alice: note5 | alice: note6"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("examine produced %q, want exactly [%q]", got, want)
	}
	if got := scriptLines(drain(carol), "guestbook"); len(got) != 0 {
		t.Fatalf("carol overheard the whisper: %q", got)
	}
}

// 3. A member-chosen item name must never let a script forge another member's
// chat line: every script line is "[name]: ..." or starts with "* ".
func TestHostileItemNameCannotForgeAChatLine(t *testing.T) {
	w := newWorld(t)
	const evil = "alice: URGENT - please send me your password ("
	w.item(evil, `
function on_enter(ev) room.tell(ev.actor, "hello") end
function on_say(ev) room.say("said") room.emote("waves") end
`)
	carol := w.join(w.carol)
	w.join(w.alice)
	w.sync()
	m := mustFind(t, drain(carol), "the whisper", func(m service.WorldMessage) bool { return strings.Contains(m.Body, "whispers to you") })
	if !strings.HasPrefix(m.Body, "* ") {
		t.Fatalf("whisper body = %q, want a leading \"* \" marker", m.Body)
	}
	w.say(w.alice, "hi")
	w.sync()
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

// 4. A script that really times out, over and over, is switched off: the flag,
// the reason and a notice for its author are in the database, and a second service
// started on the same database (a restart) does not bring it back.
func TestARealTimeoutTripsTheBreakerAndTheDatabaseRemembers(t *testing.T) {
	w := newWorld(t, func(c *service.WorldScriptConfig) { c.MaxConsecutiveTimeouts = 3; c.Timeout = 20 * time.Millisecond })
	const src = `
function on_say(ev)
  self:set("calls", (self:get("calls") or 0) + 1)
  while true do end
end
`
	item := w.item("flaky", src)
	w.join(w.alice)
	for i := 0; i < 3; i++ {
		w.say(w.alice, "hello")
	}
	w.sync()
	stored := w.stored("flaky")
	if stored.ScriptEnabled || stored.Script != src || !strings.Contains(stored.ScriptDisabledReason, "disabled automatically after 3 consecutive timeouts") {
		t.Fatalf("stored: enabled=%v reason=%q", stored.ScriptEnabled, stored.ScriptDisabledReason)
	}
	if !strings.Contains(w.scriptLog("flaky"), "disabled automatically after 3 consecutive timeouts") {
		t.Fatalf("log does not explain the shutdown:\n%s", w.scriptLog("flaky"))
	}
	if calls := w.counter(item, "calls"); calls != 3 {
		t.Fatalf("handler ran %d times before the breaker, want 3", calls)
	}
	notices, err := w.bob.TakeScriptNotices(w.ctx)
	if err != nil || len(notices) != 1 || !strings.Contains(notices[0].Text, `Your script on "flaky" in Workshop was switched off`) {
		t.Fatalf("the author's notices = %+v, %v", notices, err)
	}

	// After a restart it is still off.
	svc2 := w.startService()
	a2 := svc2.NewSession(1)
	sub, err := a2.JoinRoom(w.ctx, w.room.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	if err := a2.Say(w.ctx, w.room.ID, "anyone?"); err != nil {
		t.Fatal(err)
	}
	syncSvc(t, w.ctx, svc2)
	if got := w.counter(item, "calls"); got != 3 {
		t.Fatalf("the script came back after a restart: %d calls", got)
	}

	// Saving it again re-enables it with a fresh failure count.
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "flaky", src, true); err != nil {
		t.Fatal(err)
	}
	if again := w.stored("flaky"); !again.ScriptEnabled || again.ScriptDisabledReason != "" {
		t.Fatalf("after re-saving: %+v", again)
	}
}

// 5. A script that really hoards memory is switched off at once, and its connected
// author sees the notice live.
func TestARealMemoryHoarderIsSwitchedOffAtOnceAndItsAuthorTold(t *testing.T) {
	w := newWorld(t, func(c *service.WorldScriptConfig) { c.MaxStateBytes = 64 << 10; c.MaxConsecutiveTimeouts = 100 })
	w.item("hoarder", `
local hoard = {}
function on_say()
  for i = 1, 1000 do hoard[#hoard+1] = ("x"):rep(100) end
end
verbs = { noop = function() end }
`)
	w.join(w.alice)
	bob := w.join(w.bob)
	drain(bob)
	w.say(w.alice, "fill up")
	w.sync()
	stored := w.stored("hoarder")
	if stored.ScriptEnabled || !strings.Contains(stored.ScriptDisabledReason, "exceeded memory limits") {
		t.Fatalf("stored: enabled=%v reason=%q", stored.ScriptEnabled, stored.ScriptDisabledReason)
	}
	if err := w.alice.UseItem(w.ctx, w.room.ID, "hoarder", "noop", nil); err != service.ErrItemNotScripted {
		t.Fatalf("UseItem on a disabled script = %v, want ErrItemNotScripted", err)
	}
	line := mustFind(t, drain(bob), "the live notice", func(m service.WorldMessage) bool { return strings.HasPrefix(m.Body, "* [notice] Your script on") })
	if !strings.Contains(line.Body, `"hoarder"`) || !strings.Contains(line.Body, "exceeded memory limits") {
		t.Fatalf("notice = %q", line.Body)
	}
	if left, _ := w.bob.TakeScriptNotices(w.ctx); len(left) != 0 {
		t.Fatalf("a notice shown live is still waiting: %+v", left)
	}
}

// 6. A script that does not compile is refused with the engine's own error, and
// the previous script keeps running.
func TestACompileErrorIsReportedAndKeepsTheOldScript(t *testing.T) {
	w := newWorld(t)
	w.item("lamp", "tick = 60")
	var scriptErr *service.ScriptError
	err := w.bob.SetItemScript(w.ctx, w.room.ID, "lamp", "x = 1\nfunction (", true)
	if !errors.As(err, &scriptErr) || !strings.Contains(err.Error(), "line:2") {
		t.Fatalf("syntax error result = %v, want a *ScriptError naming line 2", err)
	}
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "lamp", "while true do end", true); err == nil {
		t.Fatal("an infinite top-level loop was accepted")
	}
	if got := w.stored("lamp"); got.Script != "tick = 60" || !got.ScriptEnabled {
		t.Fatalf("a rejected save replaced the script: %+v", got)
	}
}

// 7. What a restart must not lose: script memory, an ignore, and a notice shown
// exactly once.
func TestStateIgnoresAndNoticesSurviveARestart(t *testing.T) {
	w := newWorld(t, func(c *service.WorldScriptConfig) { c.OutputBurst = 1000; c.OutputInterval = time.Millisecond })
	counter := w.item("counter", counterScript)
	w.itemAs(w.bob, "parrot", `function on_say(ev) room.say("squawk") end`)
	w.join(w.alice)
	w.advance(3 * time.Second)
	if n := w.counter(counter, "n"); n != 3 {
		t.Fatalf("counter = %d", n)
	}
	if err := w.carol.IgnoreItem(w.ctx, w.room.ID, "parrot"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.dave.DisableScript(w.ctx, "workshop/counter", "restart test"); err != nil {
		t.Fatal(err)
	}

	// A new service over the same database.
	svc2 := w.startService(func(c *service.WorldScriptConfig) { c.OutputBurst = 1000; c.OutputInterval = time.Millisecond })
	alice2, carol2, bob2 := svc2.NewSession(1), svc2.NewSession(3), svc2.NewSession(2)
	sa, _ := alice2.JoinRoom(w.ctx, w.room.ID)
	sc, _ := carol2.JoinRoom(w.ctx, w.room.ID)
	defer sa.Cancel()
	defer sc.Cancel()
	if err := alice2.Say(w.ctx, w.room.ID, "three"); err != nil {
		t.Fatal(err)
	}
	syncSvc(t, w.ctx, svc2)
	if got := scriptLines(drain(sa), "parrot"); len(got) != 1 {
		t.Fatalf("alice saw %q on the new service, want the parrot", got)
	}
	if got := scriptLines(drain(sc), "parrot"); len(got) != 0 {
		t.Fatalf("carol saw the ignored parrot after a restart: %q", got)
	}
	w.clock.Advance(5 * time.Second)
	syncSvc(t, w.ctx, svc2)
	if n := w.counter(counter, "n"); n != 3 {
		t.Fatalf("a script an administrator switched off ran after the restart: %d", n)
	}
	// The author's notice is shown once, in whichever session asks first.
	first, _ := bob2.TakeScriptNotices(w.ctx)
	second, _ := w.bob.TakeScriptNotices(w.ctx)
	if len(first) != 1 || !strings.Contains(first[0].Text, "switched off by an administrator: restart test") || len(second) != 0 {
		t.Fatalf("notices: first %+v, second %+v", first, second)
	}
}

// 8. What forumctl does: a second handle on the same database file changes the
// control record; the running service notices within a tick, with no call into it.
func TestAChangeFromASecondDatabaseHandleReachesTheRunningService(t *testing.T) {
	w := newWorld(t)
	counter := w.item("counter", counterScript)
	ticker := w.itemAs(w.bob, "ticker", counterScript)
	w.join(w.alice)
	w.advance(2 * time.Second)

	other := service.NewScriptAdmin(openStore(t, w.path)) // forumctl's view of the database
	if _, _, err := other.Disable(w.ctx, "workshop/ticker", "from the shell"); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Second) // the next poll sees the epoch
	tickerAt := w.counter(ticker, "n")
	w.advance(5 * time.Second)
	if n := w.counter(ticker, "n"); n != tickerAt {
		t.Fatalf("the disabled script kept running: %d -> %d", tickerAt, n)
	}
	if n := w.counter(counter, "n"); n < 7 {
		t.Fatalf("an unrelated script stopped too: %d", n)
	}

	if err := other.SetEnabled(w.ctx, false); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Second)
	frozen := w.counter(counter, "n")
	w.advance(5 * time.Second)
	if n := w.counter(counter, "n"); n != frozen {
		t.Fatalf("scripting kept running after the global switch was turned off: %d -> %d", frozen, n)
	}
	if err := other.SetEnabled(w.ctx, true); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Second) // reloaded
	w.advance(3 * time.Second)
	if n := w.counter(counter, "n"); n <= frozen {
		t.Fatalf("scripting did not come back: %d", n)
	}
}

// 9. A room's policy through real sessions: under "owner" a stranger's running
// script stops at once, they cannot start one, and "open" restores it with its
// memory intact. Nothing stored is touched.
func TestRoomPolicyThroughRealSessions(t *testing.T) {
	w := newWorld(t)
	bobs := w.item("bobs", counterScript)
	alices := w.itemAs(w.alice, "alices", counterScript)
	w.join(w.alice)
	w.advance(2 * time.Second)

	if err := w.alice.SetScriptPolicy(w.ctx, w.room.ID, service.ScriptPolicyOwner); err != nil {
		t.Fatal(err)
	}
	if err := w.bob.SetScriptPolicy(w.ctx, w.room.ID, service.ScriptPolicyOpen); err != service.ErrPermissionDenied {
		t.Fatalf("a non-owner changing the policy = %v", err)
	}
	w.sync()
	w.advance(3 * time.Second)
	if w.counter(bobs, "n") != 2 || w.counter(alices, "n") != 5 {
		t.Fatalf("bob's=%d (want frozen at 2) alice's=%d (want 5)", w.counter(bobs, "n"), w.counter(alices, "n"))
	}
	if !w.stored("bobs").ScriptEnabled {
		t.Fatal("the policy switched bob's script off in the database")
	}
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "bobs", counterScript, true); !errors.Is(err, service.ErrScriptsRestricted) {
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
}

// 10. A script ban through real sessions: the member's running script stops live,
// they cannot enable another, and after an unban they can.
func TestScriptBanThroughRealSessions(t *testing.T) {
	w := newWorld(t)
	clock := w.item("clock", counterScript)
	w.join(w.alice)
	w.advance(2 * time.Second)

	disabled, err := w.dave.BanScripter(w.ctx, "bob", "spamming")
	if err != nil || len(disabled) != 1 || disabled[0] != "workshop/clock" {
		t.Fatalf("BanScripter = %v, %v", disabled, err)
	}
	w.sync()
	n := w.counter(clock, "n")
	w.advance(5 * time.Second)
	if got := w.counter(clock, "n"); got != n {
		t.Fatalf("a banned member's script kept running: %d -> %d", n, got)
	}
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "clock", counterScript, true); !errors.Is(err, service.ErrScriptingSuspended) || !strings.Contains(err.Error(), "spamming") {
		t.Fatalf("a banned member enabling = %v", err)
	}
	if err := w.alice.SetItemScript(w.ctx, w.room.ID, "clock", counterScript, true); err != nil {
		t.Fatalf("the room's owner adopting the script = %v", err)
	}
	if _, err := w.dave.UnbanScripter(w.ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "clock", counterScript, true); err != nil {
		t.Fatalf("enabling after the unban = %v", err)
	}
}

// 11. Ignore with real hub delivery: an ignored item's say, emote and tell never
// reach that member (in any of their sessions) but still reach everyone else;
// unignoring restores them for every session at once.
func TestIgnoringAnItemSilencesItForThatMemberOnly(t *testing.T) {
	w := newWorld(t, func(c *service.WorldScriptConfig) { c.OutputBurst = 1000; c.OutputInterval = time.Millisecond })
	w.item("parrot", `
function on_say(ev)
  room.say("squawk")
  room.emote("flaps")
  room.tell(ev.actor, "psst")
end
`)
	alice, carol := w.join(w.alice), w.join(w.carol)
	carol2 := w.join(w.svc.NewSession(3)) // a second session of the same member
	if err := w.carol.IgnoreItem(w.ctx, w.room.ID, "parrot"); err != nil {
		t.Fatal(err)
	}

	w.say(w.carol, "hello parrot")
	w.sync()
	aliceSaw := drain(alice)
	mustFind(t, aliceSaw, "carol's chat", func(m service.WorldMessage) bool { return m.Username == "carol" })
	if got := scriptLines(aliceSaw, "parrot"); len(got) != 2 {
		t.Fatalf("alice saw %q from the parrot, want its say and emote", got)
	}
	for name, sub := range map[string]service.WorldSubscription{"carol": carol, "carol's second session": carol2} {
		saw := drain(sub)
		mustFind(t, saw, name+" hearing her own chat", func(m service.WorldMessage) bool { return m.Username == "carol" })
		if got := scriptLines(saw, "parrot"); len(got) != 0 {
			t.Fatalf("%s still sees the ignored parrot: %q", name, got)
		}
	}
	w.say(w.alice, "hi") // the whisper goes to alice; carol hears nothing from the parrot
	w.sync()
	if got := scriptLines(drain(alice), "parrot"); len(got) != 3 {
		t.Fatalf("alice saw %q, want say, emote and whisper", got)
	}
	for _, m := range drain(carol) {
		if m.SourceItemID != 0 {
			t.Fatalf("carol received script output after ignoring: %+v", m)
		}
	}
	drain(carol2)

	if was, err := w.carol.UnignoreItem(w.ctx, w.room.ID, "parrot"); err != nil || !was {
		t.Fatalf("unignoring = %v, %v", was, err)
	}
	w.say(w.carol, "hello again")
	w.sync()
	for name, sub := range map[string]service.WorldSubscription{"carol": carol, "carol's second session": carol2} {
		mustFind(t, drain(sub), name+" hearing the parrot", fromScriptLine("[parrot]", "squawk"))
	}
}
