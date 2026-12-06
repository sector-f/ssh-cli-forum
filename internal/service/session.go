package service

import (
	"context"
	"strings"
	"time"
)

// Session scopes application operations to the authenticated SSH actor.
//
// The persistence contracts are held as unexported fields rather than embedded,
// so every operation the session exposes is written out explicitly below. That
// keeps the session's surface a deliberate choice: adding a method to
// UserService or BoardService does not silently promote it onto the session
// without an authorization decision. Callers never supply a trusted role or
// ownership flag; the acting user is resolved from actorID.
type Session struct {
	users       UserService
	accounts    *AccountService
	boards      BoardService
	permissions PermissionStore

	actorID int
}

func NewSession(actorID int, users UserService, boards BoardService, permissions PermissionStore) *Session {
	return &Session{
		users:       users,
		accounts:    NewAccountService(users),
		boards:      boards,
		permissions: permissions,
		actorID:     actorID,
	}
}

func (s *Session) actor(ctx context.Context) (User, error) {
	return ResolveActor(ctx, s.users, s.actorID)
}

func (s *Session) requireAdmin(ctx context.Context) (User, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return User{}, err
	}
	if !user.HasCapability(CapabilityAdmin) {
		return User{}, ErrPermissionDenied
	}
	return user, nil
}

func (s *Session) requireActorID(ctx context.Context, actorID int) (User, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return User{}, err
	}
	if actorID != user.ID {
		return User{}, ErrPermissionDenied
	}
	return user, nil
}

func (s *Session) CreateInvite(ctx context.Context, code string, expiresAt time.Time) error {
	if _, err := s.requireAdmin(ctx); err != nil {
		return err
	}
	return s.accounts.CreateInvite(ctx, code, expiresAt)
}

func (s *Session) ListInvites(ctx context.Context) ([]Invite, error) {
	if _, err := s.requireAdmin(ctx); err != nil {
		return nil, err
	}
	return s.users.ListInvites(ctx)
}

func (s *Session) RevokeInvite(ctx context.Context, code string) error {
	if _, err := s.requireAdmin(ctx); err != nil {
		return err
	}
	return s.users.RevokeInvite(ctx, code)
}

func (s *Session) ListUsers(ctx context.Context) ([]User, error) {
	if _, err := s.requireAdmin(ctx); err != nil {
		return nil, err
	}
	return s.users.ListUsers(ctx)
}

// GetUserProfileByUsername returns only information intended for other members
// to see. Profile reads still require an active authenticated session.
func (s *Session) GetUserProfileByUsername(ctx context.Context, username string) (UserProfile, error) {
	if _, err := s.actor(ctx); err != nil {
		return UserProfile{}, err
	}
	user, err := s.users.GetUserByUsername(ctx, username)
	if err != nil {
		return UserProfile{}, err
	}
	return publicUserProfile(user), nil
}

// ListUserProfiles is available to every active member. Administrative account
// listings remain protected by ListUsers.
func (s *Session) ListUserProfiles(ctx context.Context) ([]UserProfile, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	users, err := s.users.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	profiles := make([]UserProfile, 0, len(users))
	for _, user := range users {
		profiles = append(profiles, publicUserProfile(user))
	}
	return profiles, nil
}

func publicUserProfile(user User) UserProfile {
	return UserProfile{
		Username:    user.Username,
		DisplayName: user.DisplayName,
		Role:        user.Role,
		JoinedAt:    user.CreatedAt,
		LastSeenAt:  user.LastSeenAt,
	}
}

func (s *Session) SetUserStatus(ctx context.Context, username, status string) error {
	if _, err := s.requireAdmin(ctx); err != nil {
		return err
	}
	return s.accounts.SetUserStatus(ctx, username, status)
}

func (s *Session) CreateBoard(ctx context.Context, name string) error {
	if _, err := s.requireAdmin(ctx); err != nil {
		return err
	}
	return NewBoardManager(s.boards).CreateBoard(ctx, name)
}

func (s *Session) CreateBoardWithDetails(ctx context.Context, slug, name, description string, sortOrder, createdBy int) error {
	user, err := s.requireAdmin(ctx)
	if err != nil {
		return err
	}
	if createdBy != 0 && createdBy != user.ID {
		return ErrPermissionDenied
	}
	return NewBoardManager(s.boards).CreateBoardWithDetails(ctx, slug, name, description, sortOrder, user.ID)
}

func (s *Session) SetBoardStatus(ctx context.Context, slug, status string) error {
	if _, err := s.requireAdmin(ctx); err != nil {
		return err
	}
	return NewBoardManager(s.boards).SetBoardStatus(ctx, slug, status)
}

func (s *Session) CreateThread(ctx context.Context, title string, boardID, authorID int) error {
	_, err := s.CreateThreadWithBody(ctx, title, "", boardID, authorID)
	return err
}

func (s *Session) CreateThreadWithBody(ctx context.Context, title, body string, boardID, authorID int) (int, error) {
	user, err := s.requireActorID(ctx, authorID)
	if err != nil {
		return 0, err
	}
	board, err := s.GetBoardByID(ctx, boardID)
	if err != nil {
		return 0, err
	}
	if board.Status == BoardArchived {
		return 0, ErrBoardArchived // archived boards accept nothing
	}
	if err := board.CanPost(user); err != nil {
		return 0, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return 0, ErrEmptyThreadTitle
	}
	return s.boards.CreateThreadWithBody(ctx, title, body, boardID, user.ID)
}

func (s *Session) CreateComment(ctx context.Context, threadID, authorID int, body string) error {
	user, err := s.requireActorID(ctx, authorID)
	if err != nil {
		return err
	}
	thread, err := s.GetThreadByID(ctx, threadID)
	if err != nil {
		return err
	}
	board, err := s.GetBoardByID(ctx, thread.BoardID)
	if err != nil {
		return err
	}
	if board.Status == BoardArchived {
		return ErrBoardArchived
	}
	if err := board.CanPost(user); err != nil {
		return err
	}
	if err := thread.CanPost(user); err != nil {
		return err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return ErrEmptyCommentBody
	}
	return s.boards.CreateComment(ctx, threadID, user.ID, body)
}

func (s *Session) DeleteThread(ctx context.Context, id int) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	item, err := s.boards.GetThreadByID(ctx, id)
	if err != nil {
		return err
	}
	if err := item.CanDelete(user); err != nil {
		return err
	}
	if err := s.boards.DeleteThread(ctx, id); err != nil {
		return err
	}
	return s.permissions.DeleteRules(ctx, topicPermissions.ObjectType, id)
}
func (s *Session) DeleteComment(ctx context.Context, id int) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	item, err := s.boards.GetCommentByID(ctx, id)
	if err != nil {
		return err
	}
	if err := item.CanDelete(user); err != nil {
		return err
	}
	return s.boards.DeleteComment(ctx, id)
}

// BoardPermissions lists a board's permissions and their current rules. Any
// active member may read them; changing them needs the manage right.
func (s *Session) BoardPermissions(ctx context.Context, boardID int) ([]PermissionSetting, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	board, err := s.GetBoardByID(ctx, boardID)
	if err != nil {
		return nil, err
	}
	return permissionSettings(ctx, s.users, board.Permissions(), board)
}

// SetBoardPermission changes one of a board's rules.
func (s *Session) SetBoardPermission(ctx context.Context, boardID int, key string, base DefaultAudience, except []string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	board, err := s.GetBoardByID(ctx, boardID)
	if err != nil {
		return err
	}
	if err := board.CanManage(user); err != nil {
		return err
	}
	return setPermission(ctx, s.permissions, s.users, board.Permissions(), boardID, key, base, except)
}

// TopicPermissions lists a topic's permissions and their current rules.
func (s *Session) TopicPermissions(ctx context.Context, topicID int) ([]PermissionSetting, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	thread, err := s.GetThreadByID(ctx, topicID)
	if err != nil {
		return nil, err
	}
	return permissionSettings(ctx, s.users, thread.Permissions(), thread)
}

// SetTopicPermission changes one of a topic's rules.
func (s *Session) SetTopicPermission(ctx context.Context, topicID int, key string, base DefaultAudience, except []string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	thread, err := s.GetThreadByID(ctx, topicID)
	if err != nil {
		return err
	}
	if err := thread.CanManage(user); err != nil {
		return err
	}
	return setPermission(ctx, s.permissions, s.users, thread.Permissions(), topicID, key, base, except)
}

// The methods below are read pass-throughs that the session deliberately exposes
// to any established session without an additional actor check: the SSH layer has
// already authenticated the connection, and the TUI gates command execution on a
// fresh capability check before these are reached. They are written out
// explicitly (rather than promoted from an embedded interface) so that the set of
// unauthenticated reads is visible in one place.

// GetUserByID loads an account by ID. The TUI uses it to refresh the acting
// user's own record during a session.
func (s *Session) GetUserByID(ctx context.Context, id int) (User, error) {
	return s.users.GetUserByID(ctx, id)
}

func (s *Session) ListBoards(ctx context.Context) ([]BoardListing, error) {
	return s.boards.ListBoards(ctx)
}

// GetBoardByID loads a board together with its permission rules, so the result
// can answer CanPost.
func (s *Session) GetBoardByID(ctx context.Context, id int) (Board, error) {
	board, err := s.boards.GetBoardByID(ctx, id)
	if err != nil {
		return Board{}, err
	}
	board.rules, err = s.permissions.RulesFor(ctx, boardPermissions.ObjectType, id)
	if err != nil {
		return Board{}, err
	}
	return board, nil
}

// GetThreadByID loads a topic together with its permission rules, so the result
// can answer CanPost.
func (s *Session) GetThreadByID(ctx context.Context, id int) (Thread, error) {
	thread, err := s.boards.GetThreadByID(ctx, id)
	if err != nil {
		return Thread{}, err
	}
	thread.rules, err = s.permissions.RulesFor(ctx, topicPermissions.ObjectType, id)
	if err != nil {
		return Thread{}, err
	}
	return thread, nil
}

func (s *Session) GetBoardBySlug(ctx context.Context, slug string) (Board, error) {
	return s.boards.GetBoardBySlug(ctx, slug)
}

func (s *Session) ListThreadsPage(ctx context.Context, boardID, page, pageSize int) ([]ThreadListing, int, error) {
	return s.boards.ListThreadsPage(ctx, boardID, page, pageSize)
}

func (s *Session) RecentThreads(ctx context.Context, limit int) ([]ThreadListing, error) {
	return s.boards.RecentThreads(ctx, limit)
}

func (s *Session) ListCommentsPage(ctx context.Context, threadID, page, pageSize int) ([]Comment, int, error) {
	return s.boards.ListCommentsPage(ctx, threadID, page, pageSize)
}

// Compile-time checks keep the session facade aligned with its public contracts.
var (
	_ UserSession  = (*Session)(nil)
	_ BoardSession = (*Session)(nil)
)
