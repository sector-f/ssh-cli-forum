package service

import (
	"context"
	"fmt"
)

// Session is one connection's view of the forum. Every method begins with
// s.actor(ctx), which loads the actor and rejects a suspended account. s.actor
// is the only place that decides who may act. Callers never supply a trusted
// role or ownership flag, because Session always resolves the acting user from
// actorID.
type Session struct {
	forum   *Forum
	actorID int
}

// actor loads the acting user and confirms the account may act.
func (s *Session) actor(ctx context.Context) (User, error) {
	if s.actorID <= 0 {
		return User{}, ErrPermissionDenied
	}
	user, err := s.forum.store.GetUserByID(ctx, s.actorID)
	if err != nil {
		return User{}, fmt.Errorf("load acting user: %w", err)
	}
	if err := ValidateAccountAccess(user.Status); err != nil {
		return User{}, err
	}
	return user, nil
}

func (s *Session) requireAdmin(ctx context.Context) (User, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return User{}, err
	}
	if !user.IsAdmin() {
		return User{}, ErrPermissionDenied
	}
	return user, nil
}

// Me returns the acting user's current account.
func (s *Session) Me(ctx context.Context) (User, error) {
	return s.actor(ctx)
}
