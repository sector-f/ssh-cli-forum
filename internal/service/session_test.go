package service

import (
	"context"
	"errors"
	"testing"
	"time"
)

type profileTestUserService struct {
	UserService
	actor User
	users []User
}

func (s *profileTestUserService) GetUserByID(_ context.Context, id int) (User, error) {
	if s.actor.ID == id {
		return s.actor, nil
	}
	for _, user := range s.users {
		if user.ID == id {
			return user, nil
		}
	}
	return User{}, ErrUserNotFound
}

func (s *profileTestUserService) GetUserByUsername(_ context.Context, username string) (User, error) {
	for _, user := range s.users {
		if user.Username == username {
			return user, nil
		}
	}
	return User{}, ErrUserNotFound
}

func (s *profileTestUserService) ListUsers(context.Context) ([]User, error) {
	return append([]User(nil), s.users...), nil
}

func TestMemberCanReadPublicUserProfiles(t *testing.T) {
	joinedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	lastSeenAt := time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC)
	users := &profileTestUserService{
		actor: User{ID: 1, Username: "member", Role: RoleMember, Status: StatusActive},
		users: []User{
			{
				ID: 2, Username: "alice", DisplayName: "Alice Example",
				Role: RoleAdmin, Status: StatusActive,
				CreatedAt: joinedAt, LastSeenAt: lastSeenAt,
			},
			{
				ID: 3, Username: "bob", Role: RoleMember,
				Status: StatusSuspended, CreatedAt: joinedAt,
			},
		},
	}
	session := NewSession(users.actor.ID, users, nil, nil)

	profiles, err := session.ListUserProfiles(context.Background())
	if err != nil {
		t.Fatalf("ListUserProfiles() error = %v", err)
	}
	want := []UserProfile{
		{Username: "alice", DisplayName: "Alice Example", Role: RoleAdmin, JoinedAt: joinedAt, LastSeenAt: lastSeenAt},
		{Username: "bob", Role: RoleMember, JoinedAt: joinedAt},
	}
	if len(profiles) != len(want) {
		t.Fatalf("ListUserProfiles() returned %d profiles, want %d", len(profiles), len(want))
	}
	for i := range want {
		if profiles[i] != want[i] {
			t.Errorf("profile %d = %+v, want %+v", i, profiles[i], want[i])
		}
	}

	profile, err := session.GetUserProfileByUsername(context.Background(), "alice")
	if err != nil {
		t.Fatalf("GetUserProfileByUsername() error = %v", err)
	}
	if profile != want[0] {
		t.Fatalf("GetUserProfileByUsername() = %+v, want %+v", profile, want[0])
	}
}

func TestUserProfileReadsRequireAnActiveSession(t *testing.T) {
	users := &profileTestUserService{
		actor: User{ID: 1, Username: "member", Role: RoleMember, Status: StatusActive},
		users: []User{{ID: 2, Username: "alice", Role: RoleMember}},
	}

	unauthenticated := NewSession(0, users, nil, nil)
	if _, err := unauthenticated.ListUserProfiles(context.Background()); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("unauthenticated ListUserProfiles() error = %v, want %v", err, ErrPermissionDenied)
	}
	if _, err := unauthenticated.GetUserProfileByUsername(context.Background(), "alice"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("unauthenticated GetUserProfileByUsername() error = %v, want %v", err, ErrPermissionDenied)
	}

	users.actor.Status = StatusSuspended
	suspended := NewSession(users.actor.ID, users, nil, nil)
	if _, err := suspended.ListUserProfiles(context.Background()); !errors.Is(err, ErrUserSuspended) {
		t.Fatalf("suspended ListUserProfiles() error = %v, want %v", err, ErrUserSuspended)
	}
	if _, err := suspended.GetUserProfileByUsername(context.Background(), "alice"); !errors.Is(err, ErrUserSuspended) {
		t.Fatalf("suspended GetUserProfileByUsername() error = %v, want %v", err, ErrUserSuspended)
	}
}

func TestSessionRejectsUnknownAccountState(t *testing.T) {
	for _, test := range []struct {
		name   string
		role   string
		status string
		want   error
	}{
		{name: "unknown status", role: RoleMember, status: "pending", want: ErrInvalidStatus},
		{name: "unknown role", role: "moderator", status: StatusActive, want: ErrInvalidRole},
	} {
		t.Run(test.name, func(t *testing.T) {
			users := &profileTestUserService{
				actor: User{ID: 1, Username: "member", Role: test.role, Status: test.status},
			}
			session := NewSession(users.actor.ID, users, nil, nil)
			if _, err := session.ListUserProfiles(context.Background()); !errors.Is(err, test.want) {
				t.Fatalf("ListUserProfiles() error = %v, want %v", err, test.want)
			}
		})
	}
}
