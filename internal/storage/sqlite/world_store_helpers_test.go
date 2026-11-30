package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// A store-level fixture: a migrated database with four members seeded through the
// store's own methods, and one room. Nothing here starts the script runtime or
// the hub; these tests exercise *Store alone.
//
//	1 alice (owns the room)  2 bob  3 carol  4 dave (administrator)
type worldFixture struct {
	t    *testing.T
	s    *Store
	ctx  context.Context
	room service.WorldRoom
}

func newWorldFixture(t *testing.T) *worldFixture {
	t.Helper()
	s := openHandles(t, 1)[0]
	ctx := context.Background()
	for _, u := range []struct{ name, role string }{
		{"alice", service.RoleMember}, {"bob", service.RoleMember}, {"carol", service.RoleMember}, {"dave", service.RoleAdmin},
	} {
		code := u.name + "-invite"
		if err := s.CreateInvite(ctx, code, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateUser(ctx, u.name, []byte(u.name), code, u.role); err != nil {
			t.Fatal(err)
		}
	}
	f := &worldFixture{t: t, s: s, ctx: ctx}
	if err := s.CreateWorldRoom(ctx, "workshop", "Workshop", "A room.", 1); err != nil {
		t.Fatal(err)
	}
	room, err := s.GetWorldRoomBySlug(ctx, "workshop")
	if err != nil {
		t.Fatal(err)
	}
	f.room = room
	return f
}

// item creates an item made by creatorID and returns it.
func (f *worldFixture) item(name string, creatorID int) service.WorldItem {
	f.t.Helper()
	slug := service.Slugify(name)
	if err := f.s.CreateWorldItem(f.ctx, f.room.ID, creatorID, name, slug, "A thing."); err != nil {
		f.t.Fatal(err)
	}
	item, err := f.s.GetWorldItemBySlug(f.ctx, f.room.ID, slug)
	if err != nil {
		f.t.Fatal(err)
	}
	return item
}

// scripted creates an item and saves an enabled script on it as authorID.
func (f *worldFixture) scripted(name string, creatorID, authorID int, source string, verbs ...string) service.WorldItem {
	f.t.Helper()
	item := f.item(name, creatorID)
	w := service.ScriptWrite{Source: source, Enabled: true, AuthorID: authorID, Verbs: verbs}
	if err := f.s.SetWorldItemScript(f.ctx, f.room.ID, item.Slug, w); err != nil {
		f.t.Fatal(err)
	}
	got, err := f.s.GetWorldItemBySlug(f.ctx, f.room.ID, item.Slug)
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

func (f *worldFixture) getItem(slug string) service.WorldItem {
	f.t.Helper()
	item, err := f.s.GetWorldItemBySlug(f.ctx, f.room.ID, slug)
	if err != nil {
		f.t.Fatal(err)
	}
	return item
}

func (f *worldFixture) getRoom() service.WorldRoom {
	f.t.Helper()
	room, err := f.s.GetWorldRoomByID(f.ctx, f.room.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return room
}

func (f *worldFixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.s.db.QueryRowContext(f.ctx, query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}
