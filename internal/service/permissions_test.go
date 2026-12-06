package service

import (
	"errors"
	"testing"
)

func TestAudienceRuleAllows(t *testing.T) {
	tests := []struct {
		name string
		rule AudienceRule
		user int
		want bool
	}{
		{name: "zero value is everyone", rule: AudienceRule{}, user: 1, want: true},
		{name: "everyone with empty exceptions", rule: AudienceRule{Base: AudienceEveryone, Exceptions: []int{}}, user: 1, want: true},
		{name: "nobody", rule: AudienceRule{Base: AudienceNobody}, user: 1},
		{name: "nobody with empty exceptions", rule: AudienceRule{Base: AudienceNobody, Exceptions: []int{}}, user: 1},
		{name: "only: listed user", rule: AudienceRule{Base: AudienceNobody, Exceptions: []int{1, 2}}, user: 2, want: true},
		{name: "only: other user", rule: AudienceRule{Base: AudienceNobody, Exceptions: []int{1, 2}}, user: 3},
		{name: "everyone-except: listed user", rule: AudienceRule{Base: AudienceEveryone, Exceptions: []int{1}}, user: 1},
		{name: "everyone-except: other user", rule: AudienceRule{Base: AudienceEveryone, Exceptions: []int{1}}, user: 2, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.rule.Allows(test.user); got != test.want {
				t.Fatalf("Allows(%d) = %t, want %t", test.user, got, test.want)
			}
		})
	}
}

type testHolder struct {
	permissionRules
	owner int
}

func TestPermissionCheckPrecedence(t *testing.T) {
	denied := errors.New("denied")
	permission := Permission[testHolder]{
		Key:        "use",
		Privileged: func(h testHolder, u User) bool { return u.ID == h.owner },
		Deny:       denied,
	}
	closed := testHolder{
		owner: 1,
		permissionRules: permissionRules{rules: map[string]AudienceRule{
			"use": {Base: AudienceNobody, Exceptions: []int{3}},
		}},
	}

	tests := []struct {
		name   string
		holder testHolder
		user   User
		want   error
	}{
		{name: "admin overrides the rule", holder: closed, user: User{ID: 9, Role: RoleAdmin}},
		{name: "privileged party overrides the rule", holder: closed, user: User{ID: 1, Role: RoleMember}},
		{name: "rule allows", holder: closed, user: User{ID: 3, Role: RoleMember}},
		{name: "all three fail", holder: closed, user: User{ID: 2, Role: RoleMember}, want: denied},
		{name: "no stored rule is open", holder: testHolder{owner: 1}, user: User{ID: 2, Role: RoleMember}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := permission.Check(test.holder, test.user); !errors.Is(err, test.want) {
				t.Fatalf("Check() = %v, want %v", err, test.want)
			}
		})
	}

	permission.Privileged = nil
	if err := permission.Check(closed, User{ID: 1, Role: RoleMember}); !errors.Is(err, denied) {
		t.Fatalf("Check() without a privileged party = %v, want %v", err, denied)
	}
}

func TestPermissionSetsHaveDistinctObjectTypes(t *testing.T) {
	seen := make(map[string]bool)
	for _, objectType := range []string{
		Board{}.Permissions().ObjectType,
		Thread{}.Permissions().ObjectType,
		WorldRoom{}.Permissions().ObjectType,
	} {
		if seen[objectType] {
			t.Errorf("two permission sets store their rules as %q", objectType)
		}
		seen[objectType] = true
	}
}
