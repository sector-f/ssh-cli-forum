package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
)

// connections counts each member's open connections.
type connections struct {
	mu     sync.Mutex
	counts map[int]int
}

// Connect records that the member has a connection open. The returned function
// records that it closed; call it once. A member can have several connections.
func (f *Forum) Connect(userID int) (disconnect func()) {
	f.connections.mu.Lock()
	f.connections.counts[userID]++
	f.connections.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			f.connections.mu.Lock()
			defer f.connections.mu.Unlock()
			if f.connections.counts[userID]--; f.connections.counts[userID] == 0 {
				delete(f.connections.counts, userID)
			}
		})
	}
}

// isOnline reports whether the member has a connection open.
func (f *Forum) isOnline(userID int) bool {
	f.connections.mu.Lock()
	defer f.connections.mu.Unlock()
	return f.connections.counts[userID] > 0
}

func (f *Forum) connectedUserIDs() []int {
	f.connections.mu.Lock()
	defer f.connections.mu.Unlock()
	ids := make([]int, 0, len(f.connections.counts))
	for id := range f.connections.counts {
		ids = append(ids, id)
	}
	return ids
}

// OnlineMember is a connected member, and where in the forum they are standing.
type OnlineMember struct {
	Username string
	Rooms    []Room // rooms the viewer may enter; empty if none
	Private  bool   // standing in at least one room the viewer may not enter
}

// Online lists the connected members, sorted by username. A room the actor may
// not enter is not named: it only sets Private.
func (s *Session) Online(ctx context.Context) ([]OnlineMember, error) {
	viewer, err := s.actor(ctx)
	if err != nil {
		return nil, err
	}
	var members []OnlineMember
	for _, id := range s.forum.connectedUserIDs() {
		user, err := s.forum.store.GetUserByID(ctx, id)
		if err != nil {
			return nil, err
		}
		member := OnlineMember{Username: user.Username}
		for _, roomID := range s.forum.hub.RoomsOf(id) {
			room, err := s.forum.store.GetRoomByID(ctx, roomID)
			if err != nil {
				return nil, err
			}
			switch err := s.canEnter(ctx, viewer, room); {
			case err == nil:
				member.Rooms = append(member.Rooms, room)
			case errors.Is(err, ErrRoomEntryDenied):
				member.Private = true
			default:
				return nil, err
			}
		}
		members = append(members, member)
	}
	sort.Slice(members, func(i, j int) bool {
		return strings.ToLower(members[i].Username) < strings.ToLower(members[j].Username)
	})
	return members, nil
}
