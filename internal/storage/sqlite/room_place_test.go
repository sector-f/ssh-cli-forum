package sqlite

import (
	"context"
	"path/filepath"
	"testing"
)

func TestRoomOpenFlagBecomesPlaceRules(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	provider, err := store.migrationProvider()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 8); err != nil {
		t.Fatal(err)
	}
	addUser := func(name string) {
		t.Helper()
		if err := store.CreateInvite(ctx, name+"-invite", parseTime("9999-12-31T23:59:59Z")); err != nil {
			t.Fatal(err)
		}
		if err := store.CreateUser(ctx, name, []byte(name), name+"-invite", "member"); err != nil {
			t.Fatal(err)
		}
	}
	addUser("closed")
	addUser("open")
	if _, err := store.db.ExecContext(ctx,
		"UPDATE world_rooms SET open = 1 WHERE owner_id = (SELECT id FROM users WHERE username = 'open')"); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	addUser("newcomer") // joins after the migration

	const stranger = 99
	for name, want := range map[string]bool{"closed": false, "open": true, "newcomer": false} {
		room, err := store.GetWorldUserRoom(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		rules, err := store.RulesFor(ctx, "room", room.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := rules["place"].Allows(stranger); got != want {
			t.Errorf("%s's room: others may place = %t, want %t", name, got, want)
		}
	}
	commons, err := store.RulesFor(ctx, "room", 1)
	if err != nil || !commons["place"].Allows(stranger) {
		t.Errorf("commons rules = %+v, %v, want open to placement", commons, err)
	}
}
