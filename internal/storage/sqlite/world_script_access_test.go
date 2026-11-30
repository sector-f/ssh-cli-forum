package sqlite

import (
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// addAdmin makes an administrator (dave, id 4) and returns his session.
func (w *scriptWorld) addAdmin() *service.WorldSession {
	w.t.Helper()
	if _, err := w.store.db.Exec("INSERT INTO invites(code, created_at, expires_at) VALUES ('dave-invite', ?, '9999-12-31T23:59:59Z')", nowText()); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.store.db.Exec("INSERT INTO users(username, pubkey, invite_code, role, status, created_at) VALUES ('dave', x'01', 'dave-invite', ?, 'active', ?)", service.RoleAdmin, nowText()); err != nil {
		w.t.Fatal(err)
	}
	return w.world.NewSession(4)
}

// Anyone can read any script's source; only the creator, the room's owner and
// administrators can change it or read its log.
func TestAnyMemberCanReadAScriptButOnlyEditorsCanChangeItOrReadItsLog(t *testing.T) {
	w := newScriptWorld(t)
	ctx, room := w.ctx, w.room.ID
	const source = "verbs = { sign = function(ev) end }"
	w.item("lamp", source) // bob's
	if err := w.alice.SetRoomScript(ctx, room, "tick = 30", true); err != nil {
		t.Fatal(err)
	}
	dave := w.addAdmin()

	// carol is a stranger to both objects: she reads, with no edit rights.
	info, err := w.carol.ItemScript(ctx, room, "lamp")
	if err != nil || info.Source != source || !info.Enabled || info.CanEdit || info.Author != "bob" {
		t.Fatalf("stranger ItemScript = %+v, %v", info, err)
	}
	if len(info.Verbs) != 1 || info.Verbs[0] != "sign" {
		t.Fatalf("stranger sees verbs %v", info.Verbs)
	}
	rinfo, err := w.carol.RoomScript(ctx, room)
	if err != nil || rinfo.Source != "tick = 30" || rinfo.CanEdit || rinfo.Author != "alice" {
		t.Fatalf("stranger RoomScript = %+v, %v", rinfo, err)
	}

	// She cannot change, enable or disable either, nor read their logs.
	for _, enabled := range []bool{true, false} {
		if err := w.carol.SetItemScript(ctx, room, "lamp", "x = 1", enabled); err != service.ErrPermissionDenied {
			t.Errorf("stranger SetItemScript(enabled=%v) = %v, want permission denied", enabled, err)
		}
		if err := w.carol.SetRoomScript(ctx, room, "x = 1", enabled); err != service.ErrPermissionDenied {
			t.Errorf("stranger SetRoomScript(enabled=%v) = %v, want permission denied", enabled, err)
		}
	}
	if _, err := w.carol.ItemScriptLog(ctx, room, "lamp"); err != service.ErrPermissionDenied {
		t.Errorf("stranger ItemScriptLog = %v, want permission denied", err)
	}
	if _, err := w.carol.RoomScriptLog(ctx, room); err != service.ErrPermissionDenied {
		t.Errorf("stranger RoomScriptLog = %v, want permission denied", err)
	}
	if got, _ := w.bob.ItemScript(ctx, room, "lamp"); got.Source != source || !got.Enabled {
		t.Fatalf("a refused save changed the script: %+v", got)
	}

	// Everyone with a right keeps it: the creator, the room's owner, an admin.
	for name, s := range map[string]*service.WorldSession{"creator": w.bob, "room owner": w.alice, "admin": dave} {
		info, err := s.ItemScript(ctx, room, "lamp")
		if err != nil || !info.CanEdit || info.Source != source {
			t.Errorf("%s ItemScript = %+v, %v", name, info, err)
		}
		if _, err := s.ItemScriptLog(ctx, room, "lamp"); err != nil {
			t.Errorf("%s ItemScriptLog = %v", name, err)
		}
		if err := s.SetItemScript(ctx, room, "lamp", source, true); err != nil {
			t.Errorf("%s SetItemScript = %v", name, err)
		}
	}
	// The creator of the lamp has no say over the room's own script.
	if rinfo, err := w.bob.RoomScript(ctx, room); err != nil || rinfo.CanEdit {
		t.Fatalf("bob RoomScript = %+v, %v; want readable, not editable", rinfo, err)
	}
	for name, s := range map[string]*service.WorldSession{"room owner": w.alice, "admin": dave} {
		if rinfo, err := s.RoomScript(ctx, room); err != nil || !rinfo.CanEdit {
			t.Errorf("%s RoomScript = %+v, %v", name, rinfo, err)
		}
		if _, err := s.RoomScriptLog(ctx, room); err != nil {
			t.Errorf("%s RoomScriptLog = %v", name, err)
		}
	}
}

// Lists stay light: the source is still blanked in listings and lookups.
func TestListingsStillBlankTheSource(t *testing.T) {
	w := newScriptWorld(t)
	w.item("lamp", "x = 1")
	if err := w.alice.SetRoomScript(w.ctx, w.room.ID, "y = 1", true); err != nil {
		t.Fatal(err)
	}
	items, err := w.carol.ListItems(w.ctx, w.room.ID)
	if err != nil || len(items) != 1 || items[0].Script != "" || !items[0].ScriptEnabled {
		t.Fatalf("ListItems = %+v, %v", items, err)
	}
	item, err := w.carol.GetItemBySlug(w.ctx, w.room.ID, "lamp")
	if err != nil || item.Script != "" {
		t.Fatalf("GetItemBySlug = %+v, %v", item, err)
	}
	rooms, err := w.carol.ListRooms(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rooms {
		if strings.TrimSpace(r.Script) != "" {
			t.Fatalf("ListRooms exposes a source: %+v", r)
		}
	}
	room, err := w.carol.GetRoomBySlug(w.ctx, w.room.Slug)
	if err != nil || room.Script != "" {
		t.Fatalf("GetRoomBySlug = %+v, %v", room, err)
	}
}
