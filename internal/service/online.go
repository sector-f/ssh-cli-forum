package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
)

// noticeBuffer is how many notices can wait for a connection to read them.
const noticeBuffer = 16

// connections holds every open connection, by the member it belongs to.
type connections struct {
	mu     sync.Mutex
	byUser map[int]map[*Connection]struct{}
}

// Connection is one open connection of a member. Notices delivers short
// messages for the member until Close; a notice that would have to wait for a
// full buffer is dropped.
type Connection struct {
	Notices <-chan string

	forum   *Forum
	userID  int
	notices chan string
}

// Connect records that the member has a connection open. Call Close when it
// ends. A member can have several connections.
func (f *Forum) Connect(userID int) *Connection {
	notices := make(chan string, noticeBuffer)
	c := &Connection{Notices: notices, forum: f, userID: userID, notices: notices}
	f.connections.mu.Lock()
	defer f.connections.mu.Unlock()
	if f.connections.byUser[userID] == nil {
		f.connections.byUser[userID] = make(map[*Connection]struct{})
	}
	f.connections.byUser[userID][c] = struct{}{}
	return c
}

// Close records that the connection ended, and closes Notices. Closing twice is
// harmless.
func (c *Connection) Close() {
	registry := &c.forum.connections
	registry.mu.Lock()
	defer registry.mu.Unlock()
	open := registry.byUser[c.userID]
	if _, ok := open[c]; !ok {
		return
	}
	delete(open, c)
	if len(open) == 0 {
		delete(registry.byUser, c.userID)
	}
	close(c.notices)
}

// notify sends text to every connection of the member. A connection whose
// buffer is full misses it.
func (f *Forum) notify(userID int, text string) {
	f.connections.mu.Lock()
	defer f.connections.mu.Unlock()
	for c := range f.connections.byUser[userID] {
		select {
		case c.notices <- text:
		default:
		}
	}
}

// isOnline reports whether the member has a connection open.
func (f *Forum) isOnline(userID int) bool {
	f.connections.mu.Lock()
	defer f.connections.mu.Unlock()
	return len(f.connections.byUser[userID]) > 0
}

func (f *Forum) connectedUserIDs() []int {
	f.connections.mu.Lock()
	defer f.connections.mu.Unlock()
	ids := make([]int, 0, len(f.connections.byUser))
	for id := range f.connections.byUser {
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
