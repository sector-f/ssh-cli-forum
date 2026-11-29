package service

import (
	"context"
	"errors"
	"regexp"
	"time"
)

const (
	minUsernameLength = 3
	maxUsernameLength = 20
)

var validUsername = regexp.MustCompile("^[A-Za-z0-9_-]+$")

// AccountService implements account and invitation use cases: it validates input
// and delegates to its AccountStore. Invariants that must hold under concurrent
// callers (invite redemption, first-admin bootstrap, keeping one active
// administrator) are enforced by the store inside a transaction; see
// AccountStore.
type AccountService struct {
	users AccountStore
}

func NewAccountService(users AccountStore) *AccountService {
	return &AccountService{users: users}
}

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

func (s *AccountService) RegisterUser(ctx context.Context, username string, pubKey []byte, inviteCode string) error {
	if err := ValidateUsername(username); err != nil {
		return err
	}
	if len(pubKey) == 0 {
		return ErrUsernameInvalid
	}
	// Invite validity is enforced by the store in the same transaction as the
	// insert.
	return s.users.CreateUser(ctx, username, pubKey, inviteCode, RoleMember)
}

func (s *AccountService) BootstrapAdmin(ctx context.Context, username string, pubKey []byte) error {
	if err := ValidateUsername(username); err != nil {
		return err
	}
	if len(pubKey) == 0 {
		return ErrUsernameInvalid
	}
	// The store rejects the call with ErrAdminExists if any admin exists.
	return s.users.BootstrapAdmin(ctx, username, pubKey)
}

func (s *AccountService) CreateInvite(ctx context.Context, code string, expiresAt time.Time) error {
	if code == "" {
		return errors.New("invite code cannot be empty")
	}
	if !expiresAt.After(time.Now()) {
		return errors.New("invite expiration must be in the future")
	}
	return s.users.CreateInvite(ctx, code, expiresAt)
}

func (s *AccountService) SetUserStatus(ctx context.Context, username, status string) error {
	if err := ValidateUserStatus(status); err != nil {
		return err
	}
	// The store enforces the last-active-admin rule atomically.
	return s.users.SetUserStatus(ctx, username, status)
}
