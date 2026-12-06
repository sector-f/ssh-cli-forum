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

	want := map[string]service.Rule{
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
	for permission, rule := range want {
		got, err := store.Rule(ctx, "thing", 7, permission)
		if err != nil || !reflect.DeepEqual(got, rule) {
			t.Fatalf("Rule(%s) = %+v, %v, want %+v", permission, got, err, rule)
		}
	}
	// A permission with no row is the zero rule: open to everyone.
	for _, other := range []struct {
		objectType string
		id         int
		key        string
	}{{"thing", 8, "only"}, {"other", 7, "only"}, {"thing", 7, "missing"}} {
		if rule, err := store.Rule(ctx, other.objectType, other.id, other.key); err != nil || !reflect.DeepEqual(rule, service.Rule{}) {
			t.Fatalf("Rule(%s, %d, %s) = %+v, %v, want the zero rule", other.objectType, other.id, other.key, rule, err)
		}
	}

	// SetRule replaces, including the exception list; repeated IDs are fine.
	replacement := service.Rule{Base: service.AudienceNobody, Exceptions: []int{3, 3}}
	if err := store.SetRule(ctx, "thing", 7, "only", replacement); err != nil {
		t.Fatal(err)
	}
	got, err := store.Rule(ctx, "thing", 7, "only")
	if err != nil {
		t.Fatal(err)
	}
	if want := (service.Rule{Base: service.AudienceNobody, Exceptions: []int{3}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("replaced rule = %+v, want %+v", got, want)
	}

	if err := store.DeleteRules(ctx, "thing", 7); err != nil {
		t.Fatal(err)
	}
	assertPermissionRows(t, store, 0, 0)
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
