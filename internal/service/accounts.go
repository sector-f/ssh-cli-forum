package service

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
	// tzdata embeds the time zone database, so zone names work on servers that
	// don't have one installed.
	_ "time/tzdata"

	"github.com/sector-f/ssh-cli-forum/internal/token"
)

var ErrUnknownTimezone = errors.New("unknown time zone (use a name such as America/New_York or Europe/London)")

const (
	minUsernameLength = 3
	maxUsernameLength = 20
)

var validUsername = regexp.MustCompile("^[A-Za-z0-9_-]+$")

func ValidateUsername(username string) error {
	if username == SignupUsername || !validUsername.MatchString(username) {
		return ErrUsernameInvalid
	}
	if len(username) < minUsernameLength {
		return ErrUsernameTooShort
	}
	if len(username) > maxUsernameLength {
		return ErrUsernameTooLong
	}
	return nil
}

// UserProfile returns only information intended for other members to see.
func (s *Session) UserProfile(ctx context.Context, username string) (UserProfile, error) {
	if _, err := s.actor(ctx); err != nil {
		return UserProfile{}, err
	}
	user, err := s.forum.store.GetUserByUsername(ctx, username)
	if err != nil {
		return UserProfile{}, err
	}
	return s.forum.publicUserProfile(user), nil
}

// ListUserProfiles returns the public profile of every member, and any active
// member may call it. Administrators use ListUsers for the full account listing.
func (s *Session) ListUserProfiles(ctx context.Context) ([]UserProfile, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	users, err := s.forum.store.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	profiles := make([]UserProfile, 0, len(users))
	for _, user := range users {
		profiles = append(profiles, s.forum.publicUserProfile(user))
	}
	return profiles, nil
}

func (f *Forum) publicUserProfile(user User) UserProfile {
	return UserProfile{
		Username:   user.Username,
		Role:       user.Role,
		JoinedAt:   user.CreatedAt,
		LastSeenAt: user.LastSeenAt,
		Online:     f.isOnline(user.ID),
		Bio:        user.Bio,
	}
}

// SetBio sets the bio shown on the member's profile. If bio is empty, SetBio
// removes the member's bio.
func (s *Session) SetBio(ctx context.Context, bio string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	bio = strings.TrimSpace(bio)
	if utf8.RuneCountInString(bio) > MaxBioLength {
		return ErrBioTooLong
	}
	return s.forum.store.SetUserBio(ctx, user.ID, bio)
}

// SetTimezone sets the time zone the member's times are shown in.
func (s *Session) SetTimezone(ctx context.Context, name string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	// LoadLocation accepts "" as UTC and "Local" as the server's own zone, so
	// reject both names explicitly.
	if name == "" || name == "Local" {
		return ErrUnknownTimezone
	}
	if _, err := time.LoadLocation(name); err != nil {
		return ErrUnknownTimezone
	}
	return s.forum.store.SetUserTimezone(ctx, user.ID, name)
}

func (s *Session) ListUsers(ctx context.Context) ([]User, error) {
	if _, err := s.requireAdmin(ctx); err != nil {
		return nil, err
	}
	return s.forum.store.ListUsers(ctx)
}

func (s *Session) SetUserStatus(ctx context.Context, username, status string) error {
	if _, err := s.requireAdmin(ctx); err != nil {
		return err
	}
	if err := ValidateUserStatus(status); err != nil {
		return err
	}
	// The store enforces the last-active-admin rule atomically.
	return s.forum.store.SetUserStatus(ctx, username, status)
}

// CreateInvite makes an invitation that is valid for ttl.
func (s *Session) CreateInvite(ctx context.Context, ttl time.Duration) (Invite, error) {
	if _, err := s.requireAdmin(ctx); err != nil {
		return Invite{}, err
	}
	if ttl <= 0 {
		return Invite{}, errors.New("invite duration must be positive")
	}
	code, err := token.New(12)
	if err != nil {
		return Invite{}, err
	}
	now := time.Now()
	if err := s.forum.store.CreateInvite(ctx, code, now.Add(ttl)); err != nil {
		return Invite{}, err
	}
	return Invite{Code: code, CreatedAt: now, ExpiresAt: now.Add(ttl)}, nil
}

func (s *Session) ListInvites(ctx context.Context) ([]Invite, error) {
	if _, err := s.requireAdmin(ctx); err != nil {
		return nil, err
	}
	return s.forum.store.ListInvites(ctx)
}

func (s *Session) RevokeInvite(ctx context.Context, code string) error {
	if _, err := s.requireAdmin(ctx); err != nil {
		return err
	}
	return s.forum.store.RevokeInvite(ctx, code)
}
