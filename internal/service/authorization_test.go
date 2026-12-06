package service

import (
	"errors"
	"testing"
)

func TestValidateAccountAccess(t *testing.T) {
	if err := ValidateAccountAccess(StatusActive); err != nil {
		t.Errorf("active account: %v", err)
	}
	if err := ValidateAccountAccess(StatusSuspended); !errors.Is(err, ErrUserSuspended) {
		t.Errorf("suspended account error = %v, want %v", err, ErrUserSuspended)
	}
}

func TestRoomCanManage(t *testing.T) {
	room := WorldRoom{ID: 1, OwnerID: 10}
	tests := []struct {
		name string
		user User
		want bool
	}{
		{name: "owner", user: User{ID: 10, Role: RoleMember}, want: true},
		{name: "administrator", user: User{ID: 20, Role: RoleAdmin}, want: true},
		{name: "other member", user: User{ID: 20, Role: RoleMember}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := room.CanManage(test.user); got != test.want {
				t.Fatalf("CanManage() = %t, want %t", got, test.want)
			}
		})
	}
}
