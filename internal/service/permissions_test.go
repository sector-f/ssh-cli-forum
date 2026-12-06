package service

import (
	"context"
	"errors"
	"testing"
)

func TestRuleAllows(t *testing.T) {
	tests := []struct {
		name string
		rule Rule
		user int
		want bool
	}{
		{name: "zero value is everyone", rule: Rule{}, user: 1, want: true},
		{name: "everyone with empty exceptions", rule: Rule{Base: AudienceEveryone, Exceptions: []int{}}, user: 1, want: true},
		{name: "nobody", rule: Rule{Base: AudienceNobody}, user: 1},
		{name: "nobody with empty exceptions", rule: Rule{Base: AudienceNobody, Exceptions: []int{}}, user: 1},
		{name: "only: listed user", rule: Rule{Base: AudienceNobody, Exceptions: []int{1, 2}}, user: 2, want: true},
		{name: "only: other user", rule: Rule{Base: AudienceNobody, Exceptions: []int{1, 2}}, user: 3},
		{name: "everyone-except: listed user", rule: Rule{Base: AudienceEveryone, Exceptions: []int{1}}, user: 1},
		{name: "everyone-except: other user", rule: Rule{Base: AudienceEveryone, Exceptions: []int{1}}, user: 2, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.rule.Allows(test.user); got != test.want {
				t.Fatalf("Allows(%d) = %t, want %t", test.user, got, test.want)
			}
		})
	}
}

// fixedRule is a store that holds one rule for every permission.
type fixedRule struct {
	Store
	rule Rule
}

func (f fixedRule) Rule(context.Context, string, int, string) (Rule, error) { return f.rule, nil }

func TestPermissionCheckPrecedence(t *testing.T) {
	denied := errors.New("denied")
	closed := Rule{Base: AudienceNobody, Exceptions: []int{3}}

	tests := []struct {
		name       string
		rule       Rule
		user       User
		privileged bool
		want       error
	}{
		{name: "admin overrides the rule", rule: closed, user: User{ID: 9, Role: RoleAdmin}},
		{name: "privileged party overrides the rule", rule: closed, user: User{ID: 1, Role: RoleMember}, privileged: true},
		{name: "rule allows", rule: closed, user: User{ID: 3, Role: RoleMember}},
		{name: "all three fail", rule: closed, user: User{ID: 2, Role: RoleMember}, want: denied},
		{name: "no stored rule is open", rule: Rule{}, user: User{ID: 2, Role: RoleMember}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := &Session{forum: &Forum{store: fixedRule{rule: test.rule}}}
			err := session.check(context.Background(), BoardPost, 1, test.user, test.privileged, denied)
			if !errors.Is(err, test.want) {
				t.Fatalf("check() = %v, want %v", err, test.want)
			}
		})
	}
}

func TestPermissionsHaveDistinctObjectTypes(t *testing.T) {
	seen := make(map[string]bool)
	for _, permissions := range [][]Permission{Board{}.Permissions(), Thread{}.Permissions(), WorldRoom{}.Permissions()} {
		objectType := permissions[0].ObjectType
		if seen[objectType] {
			t.Errorf("two types store their rules as %q", objectType)
		}
		seen[objectType] = true
		for _, p := range permissions {
			if p.ObjectType != objectType {
				t.Errorf("permission %q of one type stores under %q and %q", p.Key, p.ObjectType, objectType)
			}
		}
	}
}
