package app

import (
	"context"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
	"go.uber.org/zap"
)

// visitStore records the UpdateLastSeen calls recordVisit makes.
type visitStore struct {
	service.Store
	previous time.Time
	err      error
	userIDs  []int
	ctxErrs  []error // ctx.Err() as each call saw it
}

func (s *visitStore) UpdateLastSeen(ctx context.Context, userID int) (time.Time, error) {
	s.userIDs = append(s.userIDs, userID)
	s.ctxErrs = append(s.ctxErrs, ctx.Err())
	return s.previous, s.err
}

func TestRecordVisitReturnsWhenTheMemberWasLastSeenAndRecordsTheirLeaving(t *testing.T) {
	before := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	store := &visitStore{previous: before}
	ctx, cancel := context.WithCancel(context.Background())

	lastSeen, leave := recordVisit(ctx, zap.NewNop(), service.NewForum(store), 42)
	if !lastSeen.Equal(before) {
		t.Errorf("lastSeen = %v, want %v", lastSeen, before)
	}
	if len(store.userIDs) != 1 {
		t.Fatalf("UpdateLastSeen was called %d times on connecting, want 1", len(store.userIDs))
	}

	// The connection's context is already cancelled when a member's session ends.
	cancel()
	leave()
	if len(store.userIDs) != 2 || store.userIDs[1] != 42 {
		t.Fatalf("UpdateLastSeen calls = %v, want one at connecting and one at leaving, both for 42", store.userIDs)
	}
	if store.ctxErrs[1] != nil {
		t.Errorf("leaving was recorded under a cancelled context: %v", store.ctxErrs[1])
	}
}
