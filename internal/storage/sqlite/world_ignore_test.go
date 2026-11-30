package sqlite

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestWorldItemIgnoreStore(t *testing.T) {
	w := newScriptWorld(t)
	a := w.itemAs(w.bob, "alpha", "tick = 60")
	b := w.itemAs(w.bob, "beta", "tick = 60")
	ctx, s := w.ctx, w.store

	for i := 0; i < 2; i++ { // idempotent
		if err := s.AddWorldItemIgnore(ctx, 3, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddWorldItemIgnore(ctx, 3, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.AddWorldItemIgnore(ctx, 1, a.ID); err != nil { // another user's list is separate
		t.Fatal(err)
	}
	ids, err := s.ListWorldItemIgnores(ctx, 3)
	if err != nil || !reflect.DeepEqual(ids, []int{a.ID, b.ID}) {
		t.Fatalf("ListWorldItemIgnores = %v, %v", ids, err)
	}
	items, err := s.ListIgnoredWorldItems(ctx, 3, w.room.ID)
	if err != nil || len(items) != 2 || items[0].Name != "alpha" || items[0].Slug != "alpha" || items[1].Name != "beta" {
		t.Fatalf("ListIgnoredWorldItems = %+v, %v", items, err)
	}
	other, err := s.ListIgnoredWorldItems(ctx, 3, w.room.ID+100)
	if err != nil || len(other) != 0 {
		t.Fatalf("ignored items of another room = %v, %v", other, err)
	}

	for i := 0; i < 2; i++ { // removing is idempotent too
		if err := s.RemoveWorldItemIgnore(ctx, 3, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	if ids, _ := s.ListWorldItemIgnores(ctx, 3); !reflect.DeepEqual(ids, []int{b.ID}) {
		t.Fatalf("after remove: %v", ids)
	}
	if ids, _ := s.ListWorldItemIgnores(ctx, 1); !reflect.DeepEqual(ids, []int{a.ID}) {
		t.Fatalf("another user's ignore was removed: %v", ids)
	}
}

func TestWorldItemIgnoresCascade(t *testing.T) {
	w := newScriptWorld(t)
	a := w.itemAs(w.bob, "alpha", "tick = 60")
	b := w.itemAs(w.bob, "beta", "tick = 60")
	ctx, s := w.ctx, w.store
	for _, id := range []int{a.ID, b.ID} {
		if err := s.AddWorldItemIgnore(ctx, 3, id); err != nil {
			t.Fatal(err)
		}
	}
	count := func(where string) int {
		var n int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM world_item_ignores "+where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if err := s.DeleteWorldItem(ctx, w.room.ID, "alpha"); err != nil {
		t.Fatal(err)
	}
	if n := count(fmt.Sprintf("WHERE item_id = %d", a.ID)); n != 0 {
		t.Fatalf("deleting an item left %d ignore rows", n)
	}
	if n := count(fmt.Sprintf("WHERE item_id = %d", b.ID)); n != 1 {
		t.Fatalf("deleting one item removed the other's ignore (%d rows)", n)
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM users WHERE id = 3"); err != nil {
		t.Fatalf("deleting the user: %v", err)
	}
	if n := count(""); n != 0 {
		t.Fatalf("deleting a user left %d ignore rows", n)
	}
}

const chattyParrot = `
function on_say(ev)
  room.say("squawk")
  room.emote("flaps")
  room.tell(ev.actor, "psst")
end
`

func ignoreConfig(c *service.WorldScriptConfig) {
	c.OutputBurst = 1000 // keep the output throttle out of the way
	c.OutputInterval = time.Millisecond
}

// bodies lists what the named script delivered to sub within d.
func scriptBodies(sub service.WorldSubscription, name string, d time.Duration) []string {
	return scriptLines(collect(sub, d), name)
}

func TestIgnoringAnItemSilencesItsSayEmoteAndTellForThatMemberOnly(t *testing.T) {
	w := newScriptWorldWith(t, ignoreConfig)
	w.itemAs(w.bob, "parrot", chattyParrot)
	alice, carol := w.join(w.alice), w.join(w.carol)
	carol2 := w.join(w.world.NewSession(3)) // a second session of the same member

	if err := w.carol.IgnoreItem(w.ctx, w.room.ID, "parrot"); err != nil {
		t.Fatal(err)
	}
	if err := w.carol.IgnoreItem(w.ctx, w.room.ID, "parrot"); err != nil {
		t.Fatalf("ignoring twice = %v, want no error", err)
	}

	// carol speaks: the parrot says, emotes and whispers to her.
	if err := w.carol.Say(w.ctx, w.room.ID, "hello parrot"); err != nil {
		t.Fatal(err)
	}
	// Alice sees the public lines; carol's own chat still reaches both.
	waitFor(t, alice, "carol's chat", func(m service.WorldMessage) bool { return m.Username == "carol" })
	if got := scriptBodies(alice, "parrot", 400*time.Millisecond); len(got) != 2 {
		t.Fatalf("alice saw %q from the parrot, want its say and emote", got)
	}
	for name, sub := range map[string]service.WorldSubscription{"carol": carol, "carol's second session": carol2} {
		if got := scriptBodies(sub, "parrot", 100*time.Millisecond); len(got) != 0 {
			t.Fatalf("%s still sees the ignored parrot: %q", name, got)
		}
	}

	// alice speaks: now the whisper goes to her, and carol still hears nothing.
	w.say("hi")
	if got := scriptBodies(alice, "parrot", 400*time.Millisecond); len(got) != 3 {
		t.Fatalf("alice saw %q, want say, emote and whisper", got)
	}
	// Human chat and presence still reach carol.
	bobSub := w.join(w.bob)
	if err := w.bob.Say(w.ctx, w.room.ID, "bob here"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, carol, "bob's entry", func(m service.WorldMessage) bool { return m.Kind == service.WorldEventEnter && m.Username == "bob" })
	waitFor(t, carol, "bob's chat", func(m service.WorldMessage) bool { return m.Kind == service.WorldEventSay && m.Username == "bob" })
	bobSub.Cancel()
	waitFor(t, carol, "bob's departure", func(m service.WorldMessage) bool { return m.Kind == service.WorldEventLeave && m.Username == "bob" })
	for _, m := range collect(carol, 100*time.Millisecond) {
		if m.SourceItemID != 0 {
			t.Fatalf("carol received script output after ignoring: %+v", m)
		}
	}

	// Unignoring restores delivery for both of carol's sessions at once.
	if err := w.carol.UnignoreItem(w.ctx, w.room.ID, "parrot"); err != nil {
		t.Fatal(err)
	}
	if err := w.carol.UnignoreItem(w.ctx, w.room.ID, "parrot"); err != nil {
		t.Fatalf("unignoring twice = %v, want no error", err)
	}
	if err := w.carol.Say(w.ctx, w.room.ID, "hello again"); err != nil {
		t.Fatal(err)
	}
	for name, sub := range map[string]service.WorldSubscription{"carol": carol, "carol's second session": carol2} {
		waitFor(t, sub, name+" hearing the parrot", fromScriptLine("[parrot]", "squawk"))
	}
}

func TestIgnoreSurvivesRejoinAndANewService(t *testing.T) {
	w := newScriptWorldWith(t, ignoreConfig)
	w.itemAs(w.bob, "parrot", chattyParrot)
	if err := w.carol.IgnoreItem(w.ctx, w.room.ID, "parrot"); err != nil {
		t.Fatal(err)
	}

	// Ignoring while not in the room, then joining: still ignored.
	carol := w.join(w.carol)
	alice := w.join(w.alice)
	w.say("one")
	if got := scriptBodies(alice, "parrot", 300*time.Millisecond); len(got) < 2 {
		t.Fatalf("alice saw %q", got)
	}
	if got := scriptBodies(carol, "parrot", 100*time.Millisecond); len(got) != 0 {
		t.Fatalf("carol saw the ignored parrot after joining: %q", got)
	}

	// Leave and come back.
	carol.Cancel()
	carol = w.join(w.carol)
	w.say("two")
	if got := scriptBodies(carol, "parrot", 300*time.Millisecond); len(got) != 0 {
		t.Fatalf("the ignore did not survive leaving and rejoining: %q", got)
	}

	// A fresh service over the same database, as after a server restart.
	cfg := service.WorldScriptConfig{Timeout: 500 * time.Millisecond}
	ignoreConfig(&cfg)
	world2 := service.NewWorldServiceWithConfig(w.store, w.store, cfg)
	t.Cleanup(world2.Close)
	a2, c2 := world2.NewSession(1), world2.NewSession(3)
	sa, err := a2.JoinRoom(w.ctx, w.room.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer sa.Cancel()
	sc, err := c2.JoinRoom(w.ctx, w.room.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Cancel()
	if err := a2.Say(w.ctx, w.room.ID, "three"); err != nil {
		t.Fatal(err)
	}
	if got := scriptBodies(sa, "parrot", 400*time.Millisecond); len(got) < 2 {
		t.Fatalf("alice saw %q on the new service", got)
	}
	if got := scriptBodies(sc, "parrot", 100*time.Millisecond); len(got) != 0 {
		t.Fatalf("carol saw the ignored parrot after a restart: %q", got)
	}
}

func TestIgnoreItemCommandsOnTheSession(t *testing.T) {
	w := newScriptWorldWith(t, ignoreConfig)
	w.itemAs(w.bob, "parrot", "tick = 60")
	if err := w.bob.CreateItem(w.ctx, w.room.ID, "rock", "Just a rock."); err != nil {
		t.Fatal(err)
	}
	ctx, room := w.ctx, w.room.ID

	if err := w.carol.IgnoreItem(ctx, room, "nothing"); err != service.ErrItemNotFound {
		t.Fatalf("IgnoreItem(missing) = %v, want ErrItemNotFound", err)
	}
	if err := w.carol.UnignoreItem(ctx, room, "nothing"); err != service.ErrItemNotFound {
		t.Fatalf("UnignoreItem(missing) = %v, want ErrItemNotFound", err)
	}
	if err := w.carol.UnignoreItem(ctx, room, "parrot"); err != nil {
		t.Fatalf("UnignoreItem(never ignored) = %v, want nil", err)
	}
	// Any item may be ignored, scripted or not; slugs resolve like GetItemBySlug.
	for _, slug := range []string{"Parrot", "rock"} {
		if err := w.carol.IgnoreItem(ctx, room, slug); err != nil {
			t.Fatalf("IgnoreItem(%s) = %v", slug, err)
		}
	}
	items, err := w.carol.IgnoredItems(ctx, room)
	if err != nil || len(items) != 2 || items[0].Slug != "parrot" || items[1].Slug != "rock" {
		t.Fatalf("IgnoredItems = %+v, %v", items, err)
	}
	for _, item := range items {
		if item.Script != "" {
			t.Fatalf("IgnoredItems exposed script source: %+v", item)
		}
	}
	if items, _ := w.alice.IgnoredItems(ctx, room); len(items) != 0 {
		t.Fatalf("alice's list shows carol's ignores: %+v", items)
	}
	if err := w.carol.UnignoreItem(ctx, room, "rock"); err != nil {
		t.Fatal(err)
	}
	if items, _ := w.carol.IgnoredItems(ctx, room); len(items) != 1 || items[0].Slug != "parrot" {
		t.Fatalf("after unignore: %+v", items)
	}
	// Deleting the item clears the ignore.
	if err := w.bob.DeleteItem(ctx, room, "parrot"); err != nil {
		t.Fatal(err)
	}
	if items, _ := w.carol.IgnoredItems(ctx, room); len(items) != 0 {
		t.Fatalf("a deleted item is still listed: %+v", items)
	}
}
