package sqlite

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

const counterScript = `tick = 1  function on_tick() self:set("n", (self:get("n") or 0) + 1) end`

// Every administrative method checks the capability itself, whatever hid the
// commands in the terminal.
func TestScriptAdminMethodsRequireAnAdministrator(t *testing.T) {
	w := newScriptWorld(t)
	w.item("lamp", "x = 1")
	dave := w.addAdmin()
	for name, s := range map[string]*service.WorldSession{"room owner": w.alice, "creator": w.bob, "stranger": w.carol} {
		if _, err := s.ScriptingStatus(w.ctx); err != service.ErrPermissionDenied {
			t.Errorf("%s ScriptingStatus = %v", name, err)
		}
		if err := s.SetScriptingEnabled(w.ctx, false); err != service.ErrPermissionDenied {
			t.Errorf("%s SetScriptingEnabled = %v", name, err)
		}
		if _, err := s.ListScriptedObjects(w.ctx); err != service.ErrPermissionDenied {
			t.Errorf("%s ListScriptedObjects = %v", name, err)
		}
		if _, err := s.DisableScript(w.ctx, "workshop/lamp", "x"); err != service.ErrPermissionDenied {
			t.Errorf("%s DisableScript = %v", name, err)
		}
		if _, err := s.BanScripter(w.ctx, "bob", "x"); err != service.ErrPermissionDenied {
			t.Errorf("%s BanScripter = %v", name, err)
		}
		if _, err := s.UnbanScripter(w.ctx, "bob"); err != service.ErrPermissionDenied {
			t.Errorf("%s UnbanScripter = %v", name, err)
		}
		if _, err := s.ScriptBans(w.ctx); err != service.ErrPermissionDenied {
			t.Errorf("%s ScriptBans = %v", name, err)
		}
	}
	if on, _ := w.scriptEnabled("lamp"); !on {
		t.Fatal("a refused call changed a script")
	}
	if status, err := dave.ScriptingStatus(w.ctx); err != nil || !status.Enabled {
		t.Fatalf("admin ScriptingStatus = %+v, %v", status, err)
	}
}

func TestAdminListShowsEveryScriptedObject(t *testing.T) {
	w := newScriptWorld(t)
	w.item("lamp", "x = 1")
	w.item("clock", counterScript)
	if err := w.bob.CreateItem(w.ctx, w.room.ID, "rock", "A rock."); err != nil { // no script: not listed
		t.Fatal(err)
	}
	if err := w.alice.SetRoomScript(w.ctx, w.room.ID, "tick = 30", true); err != nil {
		t.Fatal(err)
	}
	if err := w.alice.SetItemScript(w.ctx, w.room.ID, "lamp", "x = 1", false); err != nil { // alice switches it off
		t.Fatal(err)
	}
	dave := w.addAdmin()
	objects, err := dave.ListScriptedObjects(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, o := range objects {
		got = append(got, o.Path)
	}
	if want := "workshop,workshop/clock,workshop/lamp"; strings.Join(got, ",") != want {
		t.Fatalf("paths = %v, want %s", got, want)
	}
	room, clock, lamp := objects[0], objects[1], objects[2]
	if room.Kind != service.WorldOwnerRoom || room.Owner != "alice" || room.Author != "alice" || !room.Enabled || room.SourceBytes != len("tick = 30") || room.UpdatedAt.IsZero() {
		t.Errorf("room entry = %+v", room)
	}
	if clock.Kind != service.WorldOwnerItem || clock.Owner != "bob" || clock.Author != "bob" || !clock.Enabled || clock.SourceBytes != len(counterScript) {
		t.Errorf("clock entry = %+v", clock)
	}
	if lamp.Enabled || lamp.DisabledReason != "disabled by alice" || lamp.Author != "bob" {
		t.Errorf("lamp entry = %+v", lamp)
	}
	text := strings.Join(service.FormatScriptList(objects), "\n")
	for _, want := range []string{"PATH", "workshop/lamp", "disabled by alice", "off", "workshop/clock"} {
		if !strings.Contains(text, want) {
			t.Errorf("formatted list lacks %q:\n%s", want, text)
		}
	}
}

// Disabling a script as an administrator: flag and reason in the database, a
// notice for its author, and the running script stops at once.
func TestAdminDisableStopsTheScriptAndTellsTheAuthor(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("clock", counterScript)
	dave := w.addAdmin()
	w.join(w.alice)
	bob := w.join(w.bob)
	drain(bob)
	w.advance(2 * time.Second)
	if n := w.counter(item, "n"); n != 2 {
		t.Fatalf("counter = %d, want 2", n)
	}

	changed, err := dave.DisableScript(w.ctx, "workshop/clock", "too noisy")
	if err != nil || !changed {
		t.Fatalf("DisableScript = %v, %v", changed, err)
	}
	info, _ := w.bob.ItemScript(w.ctx, w.room.ID, "clock")
	if info.Enabled || info.DisabledReason != "disabled by an administrator: too noisy" || info.Author != "bob" {
		t.Fatalf("script after admin disable = %+v", info)
	}
	w.sync() // Refresh was queued: the loop has looked at the control record
	w.advance(10 * time.Second)
	if n := w.counter(item, "n"); n != 2 {
		t.Fatalf("the script kept running after it was disabled: %d", n)
	}

	// Bob is connected, so he saw the notice at once; nothing is left waiting.
	line := mustFind(t, drain(bob), "the live notice", func(m service.WorldMessage) bool {
		return strings.HasPrefix(m.Body, "* [notice] ")
	})
	if want := `Your script on "clock" in Workshop was switched off by an administrator: too noisy.`; !strings.Contains(line.Body, want) {
		t.Fatalf("notice = %q, want it to contain %q", line.Body, want)
	}
	if left, _ := w.bob.TakeScriptNotices(w.ctx); len(left) != 0 {
		t.Fatalf("a notice shown live is still waiting: %+v", left)
	}

	// Disabling it again changes nothing and tells nobody.
	if changed, err := dave.DisableScript(w.ctx, "workshop/clock", "again"); err != nil || changed {
		t.Fatalf("second DisableScript = %v, %v; want false, nil", changed, err)
	}
	// An offline author finds the notice later.
	w2 := newScriptWorld(t)
	w2.item("clock", counterScript)
	dave2 := w2.addAdmin()
	if _, err := dave2.DisableScript(w2.ctx, "workshop/clock", ""); err != nil {
		t.Fatal(err)
	}
	notices, _ := w2.bob.TakeScriptNotices(w2.ctx)
	if len(notices) != 1 || !strings.HasSuffix(notices[0].Text, "was switched off by an administrator.") {
		t.Fatalf("offline notices = %+v", notices)
	}
}

// The control epoch alone (what forumctl does, with no in-process call) stops a
// running script within a tick.
func TestAdminDisableFromAnotherProcessTakesEffectThroughTheEpoch(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("clock", counterScript)
	w.join(w.alice)
	w.advance(2 * time.Second)

	// forumctl: a separate ScriptAdmin on the same database, the runtime not told.
	if _, _, err := service.NewScriptAdmin(w.store).Disable(w.ctx, "workshop/clock", "from the shell"); err != nil {
		t.Fatal(err)
	}
	w.advance(time.Second) // the next poll sees the new epoch
	before := w.counter(item, "n")
	w.advance(10 * time.Second)
	if n := w.counter(item, "n"); n != before {
		t.Fatalf("the script kept running: %d -> %d", before, n)
	}
}

func TestBanDisablesTheirScriptsAndBlocksEnablingUntilUnbanned(t *testing.T) {
	w := newScriptWorld(t)
	w.item("clock", counterScript) // bob's
	w.item("lamp", "x = 1")        // bob's, but alice edits it below
	w.item("flag", "y = 1")        // bob's
	if err := w.alice.SetItemScript(w.ctx, w.room.ID, "lamp", "x = 2", true); err != nil {
		t.Fatal(err) // alice is now its last editor
	}
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "flag", "y = 1", false); err != nil { // already off
		t.Fatal(err)
	}
	dave := w.addAdmin()
	w.join(w.alice)

	disabled, err := dave.BanScripter(w.ctx, "bob", "spamming")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(disabled, ",") != "workshop/clock" {
		t.Fatalf("disabled = %v, want only bob's enabled script that he last edited", disabled)
	}
	if on, _ := w.scriptEnabled("clock"); on {
		t.Fatal("bob's script is still enabled")
	}
	info, _ := w.carol.ItemScript(w.ctx, w.room.ID, "clock")
	if info.DisabledReason != "scripting suspended by an administrator: spamming" {
		t.Fatalf("reason = %q", info.DisabledReason)
	}
	if on, _ := w.scriptEnabled("lamp"); !on {
		t.Fatal("a script alice last edited was switched off by bob's ban")
	}

	// He cannot enable anything, and is told why; switching off is fine.
	err = w.bob.SetItemScript(w.ctx, w.room.ID, "clock", counterScript, true)
	if !errors.Is(err, service.ErrScriptingSuspended) || !strings.Contains(err.Error(), "spamming") {
		t.Fatalf("banned enable = %v, want ErrScriptingSuspended mentioning the reason", err)
	}
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "clock", counterScript, false); err != nil {
		t.Fatalf("a banned member switching a script off = %v", err)
	}
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "flag", "y = 2", true); !errors.Is(err, service.ErrScriptingSuspended) {
		t.Fatalf("banned save of another script = %v", err)
	}

	bans, err := dave.ScriptBans(w.ctx)
	if err != nil || len(bans) != 1 || bans[0].Username != "bob" || bans[0].BannedBy != "dave" || bans[0].Reason != "spamming" {
		t.Fatalf("bans = %+v, %v", bans, err)
	}
	notices, _ := w.bob.TakeScriptNotices(w.ctx)
	if len(notices) != 1 || !strings.Contains(notices[0].Text, "suspended by an administrator: spamming") || !strings.Contains(notices[0].Text, "workshop/clock") {
		t.Fatalf("bob's notices = %+v", notices)
	}

	// Unban: allowed again, but nothing was switched back on for him.
	was, err := dave.UnbanScripter(w.ctx, "bob")
	if err != nil || !was {
		t.Fatalf("UnbanScripter = %v, %v", was, err)
	}
	if on, _ := w.scriptEnabled("clock"); on {
		t.Fatal("unbanning switched his script back on")
	}
	if bans, _ := dave.ScriptBans(w.ctx); len(bans) != 0 {
		t.Fatalf("bans after unban = %+v", bans)
	}
	if err := w.bob.SetItemScript(w.ctx, w.room.ID, "clock", counterScript, true); err != nil {
		t.Fatalf("enabling after unban = %v", err)
	}
	if was, _ := dave.UnbanScripter(w.ctx, "bob"); was {
		t.Fatal("unbanning twice reported a ban")
	}
	if _, err := dave.BanScripter(w.ctx, "nobody", ""); !errors.Is(err, service.ErrUserNotFound) {
		t.Fatalf("banning an unknown member = %v", err)
	}
}

// A ban is also live: the running script stops without a restart.
func TestBanStopsRunningScriptsLive(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("clock", counterScript)
	dave := w.addAdmin()
	w.join(w.alice)
	w.advance(2 * time.Second)
	if _, err := dave.BanScripter(w.ctx, "bob", ""); err != nil {
		t.Fatal(err)
	}
	w.sync()
	n := w.counter(item, "n")
	w.advance(10 * time.Second)
	if got := w.counter(item, "n"); got != n {
		t.Fatalf("a banned member's script kept running: %d -> %d", n, got)
	}
}

func TestAdminTargetsAreResolved(t *testing.T) {
	w := newScriptWorld(t)
	w.item("lamp", "x = 1")
	if err := w.bob.CreateItem(w.ctx, w.room.ID, "rock", "A rock."); err != nil {
		t.Fatal(err)
	}
	dave := w.addAdmin()
	for _, tc := range []struct {
		target string
		want   error
	}{
		{"nowhere/lamp", service.ErrRoomNotFound},
		{"workshop/nothing", service.ErrItemNotFound},
		{"workshop/rock", service.ErrScriptTargetNoScript},
		{"workshop", service.ErrScriptTargetNoScript}, // the room has no script
		{"workshop/lamp/extra", service.ErrScriptTargetInvalid},
		{"workshop/", service.ErrScriptTargetInvalid},
		{"", service.ErrScriptTargetInvalid},
	} {
		if _, err := dave.DisableScript(w.ctx, tc.target, ""); !errors.Is(err, tc.want) {
			t.Errorf("DisableScript(%q) = %v, want %v", tc.target, err, tc.want)
		}
	}
	// A friendly spelling of the same path works, for items and for the room.
	if err := w.alice.SetRoomScript(w.ctx, w.room.ID, "y = 1", true); err != nil {
		t.Fatal(err)
	}
	if changed, err := dave.DisableScript(w.ctx, "Workshop", "r"); err != nil || !changed {
		t.Fatalf("DisableScript(room) = %v, %v", changed, err)
	}
	if changed, err := dave.DisableScript(w.ctx, " Workshop/Lamp ", "r"); err != nil || !changed {
		t.Fatalf("DisableScript(item) = %v, %v", changed, err)
	}
}

func TestAdminSwitchViaSessionStopsAndRestoresScripts(t *testing.T) {
	w := newScriptWorld(t)
	item := w.item("clock", counterScript)
	dave := w.addAdmin()
	w.join(w.alice)
	w.advance(time.Second)
	if err := dave.SetScriptingEnabled(w.ctx, false); err != nil {
		t.Fatal(err)
	}
	w.sync() // Refresh
	n := w.counter(item, "n")
	w.advance(5 * time.Second)
	if got := w.counter(item, "n"); got != n {
		t.Fatalf("the script ran while scripting was off: %d -> %d", n, got)
	}
	if status, _ := dave.ScriptingStatus(w.ctx); status.Enabled {
		t.Fatal("status says on")
	}
	if err := dave.SetScriptingEnabled(w.ctx, true); err != nil {
		t.Fatal(err)
	}
	w.sync()
	w.advance(2 * time.Second)
	if got := w.counter(item, "n"); got <= n {
		t.Fatalf("the script did not come back: %d", got)
	}
}
