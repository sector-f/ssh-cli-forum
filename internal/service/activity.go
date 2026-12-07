package service

import (
	"context"
	"time"
)

// Activity counts what others did in the forum during some period.
type Activity struct {
	Threads       int // threads started by others
	Replies       int // replies by others
	Conversations int // conversations with a message from someone else
}

// ActivitySince counts what other members did since t. A zero t returns a zero
// Activity.
func (s *Session) ActivitySince(ctx context.Context, t time.Time) (Activity, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return Activity{}, err
	}
	if t.IsZero() {
		return Activity{}, nil
	}
	return s.forum.store.ActivitySince(ctx, user.ID, t)
}
