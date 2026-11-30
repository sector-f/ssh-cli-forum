package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestWorldPersistenceAndPermissions(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "world.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, code := range []string{"alice-invite", "bob-invite"} {
		if _, err := store.db.ExecContext(ctx, "INSERT INTO invites(code, created_at, expires_at) VALUES (?, ?, ?)", code, nowText(), "9999-12-31T23:59:59Z"); err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []struct {
		name string
		code string
		role string
	}{{"alice", "alice-invite", service.RoleMember}, {"bob", "bob-invite", service.RoleMember}} {
		if _, err := store.db.ExecContext(ctx, "INSERT INTO users(username, pubkey, invite_code, role, status, created_at) VALUES (?, x'01', ?, ?, 'active', ?)", user.name, user.code, user.role, nowText()); err != nil {
			t.Fatal(err)
		}
	}

	world := service.NewWorldService(store, store)
	alice := world.NewSession(1)
	bob := world.NewSession(2)
	workshop, err := alice.CreateRoom(ctx, "Workshop", "A shared place to build things.")
	if err != nil {
		t.Fatal(err)
	}
	lounge, err := bob.CreateRoom(ctx, "Community Lounge", "A place to meet.")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.CreateDoor(ctx, workshop.ID, "lounge", lounge.Slug, "workshop"); err != nil {
		t.Fatal(err)
	}
	workshopDoors, err := alice.ListDoors(ctx, workshop.ID)
	if err != nil || len(workshopDoors) != 1 || workshopDoors[0].TargetRoomID != lounge.ID {
		t.Fatalf("workshop doors = %+v, error = %v", workshopDoors, err)
	}
	loungeDoors, err := bob.ListDoors(ctx, lounge.ID)
	if err != nil || len(loungeDoors) != 1 || loungeDoors[0].TargetRoomID != workshop.ID {
		t.Fatalf("lounge doors = %+v, error = %v", loungeDoors, err)
	}

	// A second SSH session for the same account must not be able to speak
	// in a room that only the first session has entered.
	alicePresence, err := alice.JoinRoom(ctx, workshop.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer alicePresence.Cancel()
	// Joining announces alice's own arrival; discard it before checking speech.
	<-alicePresence.Events
	otherAliceSession := world.NewSession(1)
	if err := otherAliceSession.Say(ctx, workshop.ID, "ghost message"); err != service.ErrPermissionDenied {
		t.Fatalf("unjoined session Say() error = %v, want permission denied", err)
	}
	if err := alice.Say(ctx, workshop.ID, "hello"); err != nil {
		t.Fatalf("joined session could not speak: %v", err)
	}
	select {
	case message := <-alicePresence.Events:
		if message.Username != "alice" || message.Body != "hello" {
			t.Fatalf("room message = %+v, want alice: hello", message)
		}
	default:
		t.Fatal("joined session did not receive its room message")
	}

	if err := bob.CreateItem(ctx, workshop.ID, "strange device", "A device with unfamiliar markings."); err != nil {
		t.Fatal(err)
	}
	items, err := alice.ListItems(ctx, workshop.ID)
	if err != nil || len(items) != 1 || items[0].Creator != "bob" {
		t.Fatalf("workshop items = %+v, error = %v", items, err)
	}
	if err := bob.SetRoomDescription(ctx, workshop.ID, "Changed by a visitor"); err != service.ErrPermissionDenied {
		t.Fatalf("visitor description update error = %v, want permission denied", err)
	}
	if err := bob.CreateDoor(ctx, workshop.ID, "back door", lounge.Slug, "back"); err != service.ErrPermissionDenied {
		t.Fatalf("visitor door creation error = %v, want permission denied", err)
	}
	if err := bob.DeleteItem(ctx, workshop.ID, "strange-device"); err != nil {
		t.Fatalf("item creator should be able to remove their item: %v", err)
	}
	items, err = alice.ListItems(ctx, workshop.ID)
	if err != nil || len(items) != 0 {
		t.Fatalf("items after removal = %+v, error = %v", items, err)
	}
}

func TestWorldDataSurvivesStoreReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "persistent-world.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := store.db.ExecContext(ctx, "INSERT INTO invites(code, created_at, expires_at) VALUES('invite', ?, '9999-12-31T23:59:59Z')", nowText()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO users(username, pubkey, invite_code, role, status, created_at) VALUES('alice', x'01', 'invite', 'member', 'active', ?)", nowText()); err != nil {
		t.Fatal(err)
	}
	world := service.NewWorldService(store, store)
	alice := world.NewSession(1)
	room, err := alice.CreateRoom(ctx, "Persistent Room", "Still here after restart.")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.CreateItem(ctx, room.ID, "note", "A note left behind."); err != nil {
		t.Fatal(err)
	}
	destination, err := alice.CreateRoom(ctx, "Destination", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.CreateDoor(ctx, room.ID, "exit", destination.Slug, "entrance"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.Migrate(); err != nil {
		t.Fatal(err)
	}
	persisted, err := reopened.GetWorldRoomBySlug(ctx, "persistent-room")
	if err != nil || persisted.Description != "Still here after restart." {
		t.Fatalf("persisted room = %+v, error = %v", persisted, err)
	}
	items, err := reopened.ListWorldItems(ctx, persisted.ID)
	if err != nil || len(items) != 1 || items[0].Description != "A note left behind." {
		t.Fatalf("persisted items = %+v, error = %v", items, err)
	}

	persistedDoors, err := reopened.ListWorldDoors(ctx, persisted.ID)
	if err != nil || len(persistedDoors) != 1 || persistedDoors[0].TargetRoomSlug != destination.Slug {
		t.Fatalf("persisted doors = %+v, error = %v", persistedDoors, err)
	}
	persistedReturnDoors, err := reopened.ListWorldDoors(ctx, destination.ID)
	if err != nil || len(persistedReturnDoors) != 1 || persistedReturnDoors[0].TargetRoomSlug != persisted.Slug {
		t.Fatalf("persisted reciprocal doors = %+v, error = %v", persistedReturnDoors, err)
	}
}

func TestWorldScriptStorage(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "scripts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := store.db.ExecContext(ctx, "INSERT INTO invites(code, created_at, expires_at) VALUES (?, ?, ?)", "inv", nowText(), "9999-12-31T23:59:59Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO users(username, pubkey, invite_code, role, status, created_at) VALUES ('alice', x'01', 'inv', ?, 'active', ?)", service.RoleMember, nowText()); err != nil {
		t.Fatal(err)
	}
	world := service.NewWorldService(store, store)
	alice := world.NewSession(1)
	room, err := alice.CreateRoom(ctx, "Workshop", "A room.")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.CreateItem(ctx, room.ID, "parrot", "A green parrot."); err != nil {
		t.Fatal(err)
	}

	item, err := store.GetWorldItemBySlug(ctx, room.ID, "parrot")
	if err != nil || item.Script != "" || item.ScriptEnabled {
		t.Fatalf("new item = %+v, err = %v; want inert", item, err)
	}
	if err := store.SetWorldItemScript(ctx, room.ID, "parrot", service.ScriptWrite{Source: "tick = 30", Enabled: true, AuthorID: 1}); err != nil {
		t.Fatal(err)
	}
	item, err = store.GetWorldItemBySlug(ctx, room.ID, "parrot")
	if err != nil || item.Script != "tick = 30" || !item.ScriptEnabled {
		t.Fatalf("item after SetWorldItemScript = %+v, err = %v", item, err)
	}
	if err := store.SetWorldItemScript(ctx, room.ID, "parrot", service.ScriptWrite{Source: "tick = 30"}); err != nil {
		t.Fatal(err)
	}
	if item, _ = store.GetWorldItemBySlug(ctx, room.ID, "parrot"); item.ScriptEnabled {
		t.Fatal("item script should be disabled")
	}
	if err := store.SetWorldItemScript(ctx, room.ID, "missing", service.ScriptWrite{Source: "x", Enabled: true}); err != service.ErrItemNotFound {
		t.Fatalf("script on missing item error = %v, want ErrItemNotFound", err)
	}

	if err := store.SetWorldRoomScript(ctx, room.ID, service.ScriptWrite{Source: "tick = 60", Enabled: true, AuthorID: 1}); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetWorldRoomBySlug(ctx, room.Slug)
	if err != nil || got.Script != "tick = 60" || !got.ScriptEnabled {
		t.Fatalf("room after SetWorldRoomScript = %+v, err = %v", got, err)
	}
	if err := store.SetWorldRoomScript(ctx, 9999, service.ScriptWrite{Source: "x", Enabled: true}); err != service.ErrRoomNotFound {
		t.Fatalf("script on missing room error = %v, want ErrRoomNotFound", err)
	}

	if _, ok, err := store.GetWorldObjectState(ctx, service.WorldOwnerItem, item.ID, "k"); err != nil || ok {
		t.Fatalf("missing state = ok %v, err %v", ok, err)
	}
	if err := store.SetWorldObjectState(ctx, service.WorldOwnerItem, item.ID, "k", `"one"`); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := store.GetWorldObjectState(ctx, service.WorldOwnerItem, item.ID, "k"); err != nil || !ok || v != `"one"` {
		t.Fatalf("state = %q, %v, %v", v, ok, err)
	}
	if err := store.SetWorldObjectState(ctx, service.WorldOwnerItem, item.ID, "k", `"two"`); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := store.GetWorldObjectState(ctx, service.WorldOwnerItem, item.ID, "k"); v != `"two"` {
		t.Fatalf("overwritten state = %q", v)
	}
	if err := store.SetWorldObjectState(ctx, service.WorldOwnerItem, item.ID, "j", `1`); err != nil {
		t.Fatal(err)
	}
	if n, err := store.CountWorldObjectState(ctx, service.WorldOwnerItem, item.ID); err != nil || n != 2 {
		t.Fatalf("count = %d, %v; want 2", n, err)
	}
	if n, _ := store.CountWorldObjectState(ctx, service.WorldOwnerRoom, item.ID); n != 0 {
		t.Fatalf("room-kind count for the same id = %d, want 0", n)
	}

	// Deleting an item discards its memory.
	if err := store.DeleteWorldItem(ctx, room.ID, "parrot"); err != nil {
		t.Fatal(err)
	}
	if n, _ := store.CountWorldObjectState(ctx, service.WorldOwnerItem, item.ID); n != 0 {
		t.Fatalf("state survived item deletion: %d keys", n)
	}
	if err := store.DeleteWorldItem(ctx, room.ID, "parrot"); err != service.ErrItemNotFound {
		t.Fatalf("second delete error = %v, want ErrItemNotFound", err)
	}
}

// A script's author, save time and disabled reason round trip through the store,
// for items and rooms alike.
func TestWorldScriptProvenanceRoundTrip(t *testing.T) {
	w := newScriptWorld(t)
	ctx := w.ctx
	if err := w.bob.CreateItem(ctx, w.room.ID, "lamp", "A lamp."); err != nil {
		t.Fatal(err)
	}
	lamp := func() service.WorldItem {
		t.Helper()
		item, err := w.store.GetWorldItemBySlug(ctx, w.room.ID, "lamp")
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	room := func() service.WorldRoom {
		t.Helper()
		r, err := w.store.GetWorldRoomByID(ctx, w.room.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// A fresh object has no provenance at all.
	if item := lamp(); item.ScriptAuthorID != 0 || item.ScriptAuthor != "" || !item.ScriptUpdatedAt.IsZero() || item.ScriptDisabledReason != "" {
		t.Fatalf("fresh item has provenance: %+v", item)
	}

	// Enabling records author (2 = bob) and time.
	if err := w.store.SetWorldItemScript(ctx, w.room.ID, "lamp", service.ScriptWrite{Source: "x = 1", Enabled: true, AuthorID: 2}); err != nil {
		t.Fatal(err)
	}
	item := lamp()
	if item.ScriptAuthorID != 2 || item.ScriptAuthor != "bob" || item.ScriptUpdatedAt.IsZero() || item.ScriptDisabledReason != "" {
		t.Fatalf("after enabling: %+v", item)
	}
	saved := item.ScriptUpdatedAt

	// Disabling by someone else keeps the author and time and records the reason.
	if err := w.store.SetWorldItemScript(ctx, w.room.ID, "lamp", service.ScriptWrite{Source: "x = 1", AuthorID: 1, Reason: "disabled by alice"}); err != nil {
		t.Fatal(err)
	}
	item = lamp()
	if item.ScriptEnabled || item.ScriptAuthor != "bob" || !item.ScriptUpdatedAt.Equal(saved) || item.ScriptDisabledReason != "disabled by alice" {
		t.Fatalf("after disabling: %+v (saved at %v)", item, saved)
	}

	// Re-enabling by alice makes her the author and clears the reason.
	if err := w.store.SetWorldItemScript(ctx, w.room.ID, "lamp", service.ScriptWrite{Source: "x = 2", Enabled: true, AuthorID: 1}); err != nil {
		t.Fatal(err)
	}
	item = lamp()
	if !item.ScriptEnabled || item.ScriptAuthor != "alice" || item.ScriptDisabledReason != "" || !item.ScriptUpdatedAt.After(saved) {
		t.Fatalf("after re-enabling: %+v", item)
	}

	// The conditional disable records its reason and keeps the author.
	if changed, err := w.store.DisableWorldItemScript(ctx, item.ID, "x = 2", "disabled automatically: boom"); err != nil || !changed {
		t.Fatal(err)
	}
	if item = lamp(); item.ScriptEnabled || item.ScriptDisabledReason != "disabled automatically: boom" || item.ScriptAuthor != "alice" {
		t.Fatalf("after DisableWorldItemScript: %+v", item)
	}

	// Rooms behave the same.
	if err := w.store.SetWorldRoomScript(ctx, w.room.ID, service.ScriptWrite{Source: "y = 1", Enabled: true, AuthorID: 3}); err != nil {
		t.Fatal(err)
	}
	if r := room(); r.ScriptAuthor != "carol" || r.ScriptUpdatedAt.IsZero() || r.ScriptDisabledReason != "" {
		t.Fatalf("room after enabling: %+v", r)
	}
	if changed, err := w.store.DisableWorldRoomScript(ctx, w.room.ID, "y = 1", "too slow"); err != nil || !changed {
		t.Fatal(err)
	}
	if r := room(); r.ScriptEnabled || r.ScriptDisabledReason != "too slow" || r.ScriptAuthor != "carol" {
		t.Fatalf("room after disabling: %+v", r)
	}
	if err := w.store.SetWorldRoomScript(ctx, w.room.ID, service.ScriptWrite{Source: "y = 2", Enabled: true, AuthorID: 1}); err != nil {
		t.Fatal(err)
	}
	if r := room(); r.ScriptAuthor != "alice" || r.ScriptDisabledReason != "" {
		t.Fatalf("room after re-enabling: %+v", r)
	}
}

// Rows written before migration 00006 have no provenance and must keep working.
func TestWorldScriptsFromBeforeProvenanceReadAsUnknown(t *testing.T) {
	w := newScriptWorld(t)
	if err := w.bob.CreateItem(w.ctx, w.room.ID, "old", "An old thing."); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.db.Exec("UPDATE world_items SET script = 'x = 1', script_enabled = 1 WHERE slug = 'old'"); err != nil {
		t.Fatal(err)
	}
	info, err := w.bob.ItemScript(w.ctx, w.room.ID, "old")
	if err != nil || !info.Enabled || info.Source != "x = 1" || info.Author != "" || info.AuthorID != 0 || !info.UpdatedAt.IsZero() {
		t.Fatalf("legacy script info = %+v, %v", info, err)
	}
}

// Saving and disabling through a session records the acting member and the reason.
func TestSessionSavesRecordWhoAndWhy(t *testing.T) {
	w := newScriptWorld(t)
	w.item("lamp", "x = 1") // saved by bob
	info, err := w.bob.ItemScript(w.ctx, w.room.ID, "lamp")
	if err != nil || info.Author != "bob" || info.UpdatedAt.IsZero() || !info.Enabled || !info.CanEdit {
		t.Fatalf("info after save = %+v, %v", info, err)
	}
	// The room's owner switches it off.
	if err := w.alice.SetItemScript(w.ctx, w.room.ID, "lamp", "x = 1", false); err != nil {
		t.Fatal(err)
	}
	info, _ = w.bob.ItemScript(w.ctx, w.room.ID, "lamp")
	if info.Enabled || info.DisabledReason != "disabled by alice" || info.Author != "bob" {
		t.Fatalf("info after alice disabled it = %+v", info)
	}
	// And alice re-enabling makes her the last editor.
	if err := w.alice.SetItemScript(w.ctx, w.room.ID, "lamp", "x = 1", true); err != nil {
		t.Fatal(err)
	}
	info, _ = w.bob.ItemScript(w.ctx, w.room.ID, "lamp")
	if !info.Enabled || info.DisabledReason != "" || info.Author != "alice" {
		t.Fatalf("info after alice re-enabled it = %+v", info)
	}
}
