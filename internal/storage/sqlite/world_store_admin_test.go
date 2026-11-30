package sqlite

import (
	"fmt"
	"sync"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// Control record, bans, scripted-object lists and notices: the SQL behind script
// administration.

func TestStoreWorldScriptControlDefaultsAndRoundTrip(t *testing.T) {
	f := newWorldFixture(t)
	ctx, s := f.ctx, f.s
	if enabled, epoch, err := s.GetWorldScriptControl(ctx); err != nil || !enabled || epoch != 0 {
		t.Fatalf("defaults = %v, %d, %v; want enabled, 0", enabled, epoch, err)
	}
	if err := s.SetWorldScriptingEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if enabled, epoch, err := s.GetWorldScriptControl(ctx); err != nil || enabled || epoch != 0 {
		t.Fatalf("after off = %v, %d, %v", enabled, epoch, err)
	}
	for want := int64(1); want <= 2; want++ {
		if n, err := s.BumpWorldScriptEpoch(ctx); err != nil || n != want {
			t.Fatalf("bump = %d, %v; want %d", n, err, want)
		}
	}
	if err := s.SetWorldScriptingEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if enabled, epoch, err := s.GetWorldScriptControl(ctx); err != nil || !enabled || epoch != 2 {
		t.Fatalf("after on = %v, %d, %v", enabled, epoch, err)
	}
}

func TestStoreBumpWorldScriptEpochIsAtomic(t *testing.T) {
	f := newWorldFixture(t)
	const n = 20
	var wg sync.WaitGroup
	results := make(chan int64, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := f.s.BumpWorldScriptEpoch(f.ctx)
			if err != nil {
				t.Error(err)
			}
			results <- v
		}()
	}
	wg.Wait()
	close(results)
	seen := map[int64]bool{}
	for v := range results {
		if seen[v] {
			t.Fatalf("epoch %d was handed out twice", v)
		}
		seen[v] = true
	}
	if _, epoch, _ := f.s.GetWorldScriptControl(f.ctx); epoch != n {
		t.Fatalf("epoch = %d after %d bumps", epoch, n)
	}
}

func TestStoreListWorldScriptedObjects(t *testing.T) {
	f := newWorldFixture(t)
	f.scripted("lamp", 2, 2, "x = 1")
	f.scripted("clock", 2, 2, "tick = 1")
	f.item("rock", 2) // no script: not listed
	if err := f.s.SetWorldRoomScript(f.ctx, f.room.ID, service.ScriptWrite{Source: "tick = 30", Enabled: true, AuthorID: 1}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetWorldItemScript(f.ctx, f.room.ID, "lamp", service.ScriptWrite{Source: "x = 1", Reason: "disabled by alice", AuthorID: 1}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetWorldRoomScriptPolicy(f.ctx, f.room.ID, service.ScriptPolicyOwner); err != nil {
		t.Fatal(err)
	}
	objects, err := f.s.ListWorldScriptedObjects(f.ctx)
	if err != nil || len(objects) != 3 {
		t.Fatalf("objects = %+v, %v", objects, err)
	}
	room, clock, lamp := objects[0], objects[1], objects[2] // by path
	if room.Path != "workshop" || room.Kind != service.WorldOwnerRoom || room.Owner != "alice" || room.Author != "alice" || !room.Enabled ||
		room.SourceBytes != len("tick = 30") || room.UpdatedAt.IsZero() || room.Policy != service.ScriptPolicyOwner {
		t.Errorf("room entry = %+v", room)
	}
	if clock.Path != "workshop/clock" || clock.Kind != service.WorldOwnerItem || clock.Owner != "bob" || clock.Author != "bob" || !clock.Enabled || clock.SourceBytes != len("tick = 1") {
		t.Errorf("clock entry = %+v", clock)
	}
	if lamp.Path != "workshop/lamp" || lamp.Enabled || lamp.DisabledReason != "disabled by alice" || lamp.Policy != service.ScriptPolicyOwner {
		t.Errorf("lamp entry = %+v", lamp)
	}
	byAuthor, err := f.s.ListEnabledWorldScriptsByAuthor(f.ctx, 2)
	if err != nil || len(byAuthor) != 1 || byAuthor[0].Path != "workshop/clock" {
		t.Fatalf("bob's enabled scripts = %+v, %v", byAuthor, err)
	}
}

func TestStoreForceDisableIsUnconditionalOnSourceButReportsChange(t *testing.T) {
	f := newWorldFixture(t)
	item := f.scripted("lamp", 2, 2, "x = 1")
	if err := f.s.SetWorldRoomScript(f.ctx, f.room.ID, service.ScriptWrite{Source: "y = 1", Enabled: true, AuthorID: 1}); err != nil {
		t.Fatal(err)
	}
	if changed, err := f.s.ForceDisableWorldItemScript(f.ctx, item.ID, "by an admin"); err != nil || !changed {
		t.Fatalf("ForceDisableWorldItemScript = %v, %v", changed, err)
	}
	if got := f.getItem("lamp"); got.ScriptEnabled || got.ScriptDisabledReason != "by an admin" || got.Script != "x = 1" || got.ScriptAuthor != "bob" {
		t.Fatalf("lamp = %+v", got)
	}
	if changed, _ := f.s.ForceDisableWorldItemScript(f.ctx, item.ID, "again"); changed {
		t.Fatal("disabling twice reported a change")
	}
	if got := f.getItem("lamp"); got.ScriptDisabledReason != "by an admin" {
		t.Fatalf("a second disable overwrote the reason: %q", got.ScriptDisabledReason)
	}
	if changed, err := f.s.ForceDisableWorldRoomScript(f.ctx, f.room.ID, "room off"); err != nil || !changed {
		t.Fatalf("ForceDisableWorldRoomScript = %v, %v", changed, err)
	}
	if r := f.getRoom(); r.ScriptEnabled || r.ScriptDisabledReason != "room off" {
		t.Fatalf("room = %+v", r)
	}
}

func TestStoreScriptBans(t *testing.T) {
	f := newWorldFixture(t)
	ctx, s := f.ctx, f.s
	if _, banned, err := s.GetWorldScriptBan(ctx, 2); err != nil || banned {
		t.Fatalf("a member nobody banned: %v, %v", banned, err)
	}
	if err := s.AddWorldScriptBan(ctx, 2, 4, "spamming"); err != nil {
		t.Fatal(err)
	}
	if reason, banned, err := s.GetWorldScriptBan(ctx, 2); err != nil || !banned || reason != "spamming" {
		t.Fatalf("ban = %q, %v, %v", reason, banned, err)
	}
	// Banning again updates the reason and the administrator; it is one row.
	if err := s.AddWorldScriptBan(ctx, 2, 1, "still spamming"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddWorldScriptBan(ctx, 3, 4, ""); err != nil {
		t.Fatal(err)
	}
	bans, err := s.ListWorldScriptBans(ctx)
	if err != nil || len(bans) != 2 || bans[0].Username != "bob" || bans[0].BannedBy != "alice" || bans[0].Reason != "still spamming" ||
		bans[1].Username != "carol" || bans[1].BannedBy != "dave" || bans[0].CreatedAt.IsZero() {
		t.Fatalf("bans = %+v, %v", bans, err)
	}
	if was, err := s.RemoveWorldScriptBan(ctx, 2); err != nil || !was {
		t.Fatalf("RemoveWorldScriptBan = %v, %v", was, err)
	}
	if was, _ := s.RemoveWorldScriptBan(ctx, 2); was {
		t.Fatal("removing twice reported a ban")
	}
	// A ban goes with the member; the banning administrator must exist.
	if _, err := f.s.db.Exec("DELETE FROM users WHERE id = 3"); err != nil {
		t.Fatal(err)
	}
	if n := f.count("SELECT COUNT(*) FROM world_script_bans"); n != 0 {
		t.Fatalf("%d bans survived the member", n)
	}
	if err := s.AddWorldScriptBan(ctx, 2, 999, "x"); err == nil {
		t.Fatal("a ban by a non-existent administrator was accepted")
	}
}

func TestStoreNoticesAreTakenOnceAndOldestFirst(t *testing.T) {
	f := newWorldFixture(t)
	ctx, s := f.ctx, f.s
	for _, text := range []string{"first", "second"} {
		if _, err := s.AddWorldScriptNotice(ctx, 2, text); err != nil {
			t.Fatal(err)
		}
	}
	id, err := s.AddWorldScriptNotice(ctx, 2, "third, already seen live")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkWorldScriptNoticeRead(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddWorldScriptNotice(ctx, 3, "carol's"); err != nil {
		t.Fatal(err)
	}
	got, err := s.TakeWorldScriptNotices(ctx, 2)
	if err != nil || len(got) != 2 || got[0].Text != "first" || got[1].Text != "second" || got[0].CreatedAt.IsZero() {
		t.Fatalf("TakeWorldScriptNotices = %+v, %v", got, err)
	}
	if again, err := s.TakeWorldScriptNotices(ctx, 2); err != nil || len(again) != 0 {
		t.Fatalf("second take = %+v, %v", again, err)
	}
	if carols, _ := s.TakeWorldScriptNotices(ctx, 3); len(carols) != 1 || carols[0].Text != "carol's" {
		t.Fatalf("carol's notices = %+v", carols)
	}
}

func TestStoreNoticesKeepOnlyTheNewestFifty(t *testing.T) {
	f := newWorldFixture(t)
	for i := 1; i <= service.MaxScriptNoticesPerUser+5; i++ {
		if _, err := f.s.AddWorldScriptNotice(f.ctx, 2, fmt.Sprintf("n%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.AddWorldScriptNotice(f.ctx, 3, "carol's"); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.TakeWorldScriptNotices(f.ctx, 2)
	if err != nil || len(got) != service.MaxScriptNoticesPerUser || got[0].Text != "n6" || got[len(got)-1].Text != "n55" {
		t.Fatalf("kept %d notices (%v), %v; want the newest 50: n6..n55", len(got), got, err)
	}
	if carols, _ := f.s.TakeWorldScriptNotices(f.ctx, 3); len(carols) != 1 {
		t.Fatalf("pruning one member's notices touched carol's: %d", len(carols))
	}
}

func TestStoreNoticesGoWhenTheMemberDoes(t *testing.T) {
	f := newWorldFixture(t)
	if _, err := f.s.AddWorldScriptNotice(f.ctx, 3, "for carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec("DELETE FROM users WHERE id = 3"); err != nil {
		t.Fatal(err)
	}
	if n := f.count("SELECT COUNT(*) FROM world_script_notices"); n != 0 {
		t.Fatalf("%d notices survived the member", n)
	}
}
