package sqlite

import (
	"fmt"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestNoticesAreTakenOnceAndOldestFirst(t *testing.T) {
	w := newScriptWorld(t)
	for _, text := range []string{"first", "second"} {
		if _, err := w.store.AddWorldScriptNotice(w.ctx, 2, text); err != nil {
			t.Fatal(err)
		}
	}
	id, err := w.store.AddWorldScriptNotice(w.ctx, 2, "third, already seen live")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.store.MarkWorldScriptNoticeRead(w.ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.AddWorldScriptNotice(w.ctx, 3, "carol's"); err != nil {
		t.Fatal(err)
	}

	got, err := w.bob.TakeScriptNotices(w.ctx)
	if err != nil || len(got) != 2 || got[0].Text != "first" || got[1].Text != "second" || got[0].CreatedAt.IsZero() {
		t.Fatalf("TakeScriptNotices = %+v, %v", got, err)
	}
	if again, err := w.bob.TakeScriptNotices(w.ctx); err != nil || len(again) != 0 {
		t.Fatalf("second take = %+v, %v; want none", again, err)
	}
	if carols, _ := w.carol.TakeScriptNotices(w.ctx); len(carols) != 1 || carols[0].Text != "carol's" {
		t.Fatalf("carol's notices = %+v", carols)
	}
}

func TestNoticesKeepOnlyTheNewestFifty(t *testing.T) {
	w := newScriptWorld(t)
	for i := 1; i <= service.MaxScriptNoticesPerUser+5; i++ {
		if _, err := w.store.AddWorldScriptNotice(w.ctx, 2, fmt.Sprintf("n%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.store.AddWorldScriptNotice(w.ctx, 3, "carol's"); err != nil {
		t.Fatal(err)
	}
	got, err := w.bob.TakeScriptNotices(w.ctx)
	if err != nil || len(got) != service.MaxScriptNoticesPerUser {
		t.Fatalf("kept %d notices, %v; want %d", len(got), err, service.MaxScriptNoticesPerUser)
	}
	if got[0].Text != "n6" || got[len(got)-1].Text != "n55" {
		t.Fatalf("kept %q .. %q, want the newest: n6 .. n55", got[0].Text, got[len(got)-1].Text)
	}
	// Pruning one member's notices never touches another's.
	if carols, _ := w.carol.TakeScriptNotices(w.ctx); len(carols) != 1 {
		t.Fatalf("carol has %d notices, want 1", len(carols))
	}
}

func TestNoticesGoWhenTheMemberDoes(t *testing.T) {
	w := newScriptWorld(t)
	if _, err := w.store.AddWorldScriptNotice(w.ctx, 3, "for carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.db.Exec("DELETE FROM users WHERE id = 3"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := w.store.db.QueryRow("SELECT COUNT(*) FROM world_script_notices").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d notices survived the member, %v", n, err)
	}
}

const hoarderScript = `
local hoard = {}
function on_say()
  for i = 1, 1000 do hoard[#hoard+1] = ("x"):rep(100) end
end
`

// End to end: a script that is switched off tells its author. An offline author
// finds the notice waiting, once; a connected one sees it at once and finds
// nothing waiting. The room's owner is not told about someone else's script.
func TestSwitchedOffScriptTellsItsAuthor(t *testing.T) {
	w := newScriptWorldWith(t, func(c *service.WorldScriptConfig) { c.MaxStateBytes = 64 << 10 })
	w.item("hoarder", hoarderScript) // bob's
	w.join(w.alice)
	w.say("fill up")
	w.requireDisabled("hoarder")

	got, err := w.bob.TakeScriptNotices(w.ctx)
	if err != nil || len(got) != 1 {
		t.Fatalf("bob's notices = %+v, %v", got, err)
	}
	for _, want := range []string{`Your script on "hoarder" in Workshop was switched off: `, "exceeded memory limits", "'enable-script hoarder'"} {
		if !strings.Contains(got[0].Text, want) {
			t.Errorf("notice %q lacks %q", got[0].Text, want)
		}
	}
	if again, _ := w.bob.TakeScriptNotices(w.ctx); len(again) != 0 {
		t.Fatalf("the notice came back: %+v", again)
	}
	if alices, _ := w.alice.TakeScriptNotices(w.ctx); len(alices) != 0 {
		t.Fatalf("the room's owner was told about bob's script: %+v", alices)
	}

	// Now with bob connected.
	w2 := newScriptWorldWith(t, func(c *service.WorldScriptConfig) { c.MaxStateBytes = 64 << 10 })
	w2.item("hoarder", hoarderScript)
	w2.join(w2.alice)
	bob := w2.join(w2.bob)
	drain(bob)
	w2.say("fill up")
	w2.requireDisabled("hoarder")
	line := mustFind(t, drain(bob), "the live notice", func(m service.WorldMessage) bool {
		return m.Kind == service.WorldEventEmote && strings.HasPrefix(m.Body, "* [notice] Your script on")
	})
	if !strings.Contains(line.Body, `"hoarder"`) {
		t.Fatalf("live notice = %q", line.Body)
	}
	if left, _ := w2.bob.TakeScriptNotices(w2.ctx); len(left) != 0 {
		t.Fatalf("a notice that was shown live is still waiting: %+v", left)
	}
}
