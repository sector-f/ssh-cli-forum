package sqlite

import (
	"fmt"
	"reflect"
	"testing"
)

func TestStoreWorldItemIgnoreStore(t *testing.T) {
	f := newWorldFixture(t)
	a, b := f.scripted("alpha", 2, 2, "tick = 60"), f.scripted("beta", 2, 2, "tick = 60")
	ctx, s := f.ctx, f.s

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
	items, err := s.ListIgnoredWorldItems(ctx, 3, f.room.ID)
	if err != nil || len(items) != 2 || items[0].Name != "alpha" || items[0].Slug != "alpha" || items[1].Name != "beta" {
		t.Fatalf("ListIgnoredWorldItems = %+v, %v", items, err)
	}
	if other, err := s.ListIgnoredWorldItems(ctx, 3, f.room.ID+100); err != nil || len(other) != 0 {
		t.Fatalf("ignored items of another room = %v, %v", other, err)
	}

	// Removing reports whether a row was deleted and is idempotent.
	for i, want := range []bool{true, false} {
		if removed, err := s.RemoveWorldItemIgnore(ctx, 3, a.ID); err != nil || removed != want {
			t.Fatalf("RemoveWorldItemIgnore #%d = %v, %v; want %v, nil", i+1, removed, err, want)
		}
	}
	if removed, err := s.RemoveWorldItemIgnore(ctx, 2, b.ID); err != nil || removed {
		t.Fatalf("removing an ignore this user never had = %v, %v", removed, err)
	}
	if removed, err := s.RemoveWorldItemIgnore(ctx, 3, a.ID+1000); err != nil || removed {
		t.Fatalf("removing the ignore of a missing item = %v, %v", removed, err)
	}
	if ids, _ := s.ListWorldItemIgnores(ctx, 3); !reflect.DeepEqual(ids, []int{b.ID}) {
		t.Fatalf("after remove: %v", ids)
	}
	if ids, _ := s.ListWorldItemIgnores(ctx, 1); !reflect.DeepEqual(ids, []int{a.ID}) {
		t.Fatalf("another user's ignore was removed: %v", ids)
	}
}

func TestStoreWorldItemIgnoresCascade(t *testing.T) {
	f := newWorldFixture(t)
	a, b := f.scripted("alpha", 2, 2, "tick = 60"), f.scripted("beta", 2, 2, "tick = 60")
	for _, id := range []int{a.ID, b.ID} {
		if err := f.s.AddWorldItemIgnore(f.ctx, 3, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.DeleteWorldItem(f.ctx, f.room.ID, "alpha"); err != nil {
		t.Fatal(err)
	}
	if n := f.count(fmt.Sprintf("SELECT COUNT(*) FROM world_item_ignores WHERE item_id = %d", a.ID)); n != 0 {
		t.Fatalf("deleting an item left %d ignore rows", n)
	}
	if n := f.count(fmt.Sprintf("SELECT COUNT(*) FROM world_item_ignores WHERE item_id = %d", b.ID)); n != 1 {
		t.Fatalf("deleting one item removed the other's ignore (%d rows)", n)
	}
	if _, err := f.s.db.ExecContext(f.ctx, "DELETE FROM users WHERE id = 3"); err != nil {
		t.Fatalf("deleting the user: %v", err)
	}
	if n := f.count("SELECT COUNT(*) FROM world_item_ignores"); n != 0 {
		t.Fatalf("deleting a user left %d ignore rows", n)
	}
}
