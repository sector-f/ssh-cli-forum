package sqlite

import (
	"context"
	"reflect"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestPermissionRulesRoundTrip(t *testing.T) {
	store := openWorldAuthorizationStore(t) // users 1, 2 and 3
	defer store.Close()
	ctx := context.Background()

	want := map[string]service.AudienceRule{
		"everyone": {Base: service.AudienceEveryone},
		"nobody":   {Base: service.AudienceNobody},
		"only":     {Base: service.AudienceNobody, Exceptions: []int{1, 2}},
		"except":   {Base: service.AudienceEveryone, Exceptions: []int{2}},
	}
	for permission, rule := range want {
		if err := store.SetRule(ctx, "thing", 7, permission, rule); err != nil {
			t.Fatalf("SetRule(%s): %v", permission, err)
		}
	}
	got, err := store.RulesFor(ctx, "thing", 7)
	if err != nil {
		t.Fatal(err)
	}
	// Permissions with no row are absent from the map.
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("RulesFor() = %+v, want %+v", got, want)
	}
	for _, other := range []struct {
		objectType string
		id         int
	}{{"thing", 8}, {"other", 7}} {
		if rules, err := store.RulesFor(ctx, other.objectType, other.id); err != nil || len(rules) != 0 {
			t.Fatalf("RulesFor(%s, %d) = %+v, %v, want empty", other.objectType, other.id, rules, err)
		}
	}

	// SetRule replaces, including the exception list; repeated IDs are fine.
	replacement := service.AudienceRule{Base: service.AudienceNobody, Exceptions: []int{3, 3}}
	if err := store.SetRule(ctx, "thing", 7, "only", replacement); err != nil {
		t.Fatal(err)
	}
	got, err = store.RulesFor(ctx, "thing", 7)
	if err != nil {
		t.Fatal(err)
	}
	if want := (service.AudienceRule{Base: service.AudienceNobody, Exceptions: []int{3}}); !reflect.DeepEqual(got["only"], want) {
		t.Fatalf("replaced rule = %+v, want %+v", got["only"], want)
	}

	if err := store.DeleteRules(ctx, "thing", 7); err != nil {
		t.Fatal(err)
	}
	assertPermissionRows(t, store, 0, 0)
}

func TestPermissionExceptionsCascadeWithTheUser(t *testing.T) {
	store := openWorldAuthorizationStore(t)
	defer store.Close()
	ctx := context.Background()

	rule := service.AudienceRule{Base: service.AudienceNobody, Exceptions: []int{2}}
	if err := store.SetRule(ctx, "thing", 1, "use", rule); err != nil {
		t.Fatal(err)
	}
	// A user's room refers to them without a cascade, so remove it first.
	for _, query := range []string{"DELETE FROM world_rooms WHERE owner_id = 2", "DELETE FROM users WHERE id = 2"} {
		if _, err := store.db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	assertPermissionRows(t, store, 1, 0)
}

// assertPermissionRows counts only the made-up "thing" objects; real rooms have
// rules of their own.
func assertPermissionRows(t *testing.T, store *Store, rules, exceptions int) {
	t.Helper()
	for table, want := range map[string]int{"permission_rules": rules, "permission_exceptions": exceptions} {
		var got int
		if err := store.db.QueryRow("SELECT COUNT(*) FROM " + table + " WHERE object_type = 'thing'").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s has %d rows, want %d", table, got, want)
		}
	}
}
