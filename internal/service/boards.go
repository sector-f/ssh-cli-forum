package service

import (
	"context"
	"strings"
)

func (s *Session) ListBoards(ctx context.Context) ([]Board, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	return s.forum.store.ListBoards(ctx)
}

func (s *Session) Board(ctx context.Context, id int) (Board, error) {
	if _, err := s.actor(ctx); err != nil {
		return Board{}, err
	}
	return s.forum.store.GetBoardByID(ctx, id)
}

func (s *Session) BoardBySlug(ctx context.Context, slug string) (Board, error) {
	if _, err := s.actor(ctx); err != nil {
		return Board{}, err
	}
	return s.forum.store.GetBoardBySlug(ctx, slug)
}

func (s *Session) CreateBoard(ctx context.Context, slug, name, description string) error {
	if _, err := s.requireAdmin(ctx); err != nil {
		return err
	}
	slug = Slugify(slug)
	name = strings.TrimSpace(name)
	if slug == "" {
		return ErrInvalidBoardSlug
	}
	if name == "" {
		return ErrEmptyBoardName
	}
	return s.forum.store.CreateBoard(ctx, slug, name, description)
}

func (s *Session) ArchiveBoard(ctx context.Context, slug string) error {
	if _, err := s.requireAdmin(ctx); err != nil {
		return err
	}
	return s.forum.store.SetBoardStatus(ctx, slug, BoardArchived)
}

func (s *Session) Thread(ctx context.Context, id int) (Thread, error) {
	if _, err := s.actor(ctx); err != nil {
		return Thread{}, err
	}
	return s.forum.store.GetThreadByID(ctx, id)
}

func (s *Session) ListThreads(ctx context.Context, boardID int) ([]ThreadListing, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	return s.forum.store.ListThreads(ctx, boardID)
}

func (s *Session) RecentThreads(ctx context.Context, limit int) ([]ThreadListing, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	return s.forum.store.RecentThreads(ctx, limit)
}

// CanCreateThread returns nil if the actor may start a thread in the board.
func (s *Session) CanCreateThread(ctx context.Context, boardID int) error {
	_, err := s.checkCreateThread(ctx, boardID)
	return err
}

func (s *Session) checkCreateThread(ctx context.Context, boardID int) (User, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return User{}, err
	}
	board, err := s.forum.store.GetBoardByID(ctx, boardID)
	if err != nil {
		return User{}, err
	}
	if err := s.canPost(ctx, user, board); err != nil {
		return User{}, err
	}
	return user, nil
}

// CreateThread starts a thread by the actor and returns its ID.
func (s *Session) CreateThread(ctx context.Context, boardID int, title, body string) (int, error) {
	user, err := s.checkCreateThread(ctx, boardID)
	if err != nil {
		return 0, err
	}
	if err := ValidateTitle(title); err != nil {
		return 0, err
	}
	if err := validateBody(body); err != nil {
		return 0, err
	}
	return s.forum.store.CreateThreadWithBody(ctx, strings.TrimSpace(title), body, boardID, user.ID)
}

// CanReply returns nil if the actor may reply in the thread.
func (s *Session) CanReply(ctx context.Context, threadID int) error {
	_, err := s.checkReply(ctx, threadID)
	return err
}

func (s *Session) checkReply(ctx context.Context, threadID int) (User, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return User{}, err
	}
	thread, err := s.forum.store.GetThreadByID(ctx, threadID)
	if err != nil {
		return User{}, err
	}
	if err := s.canReply(ctx, user, thread); err != nil {
		return User{}, err
	}
	return user, nil
}

func (s *Session) DeleteThread(ctx context.Context, id int) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	thread, err := s.forum.store.GetThreadByID(ctx, id)
	if err != nil {
		return err
	}
	if !thread.CanDelete(user) {
		return ErrPermissionDenied
	}
	return s.forum.store.DeleteThread(ctx, id)
}

func (s *Session) ListReplies(ctx context.Context, threadID int) ([]Reply, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	return s.forum.store.ListReplies(ctx, threadID)
}

// CreateReply adds a reply by the actor.
func (s *Session) CreateReply(ctx context.Context, threadID int, body string) error {
	user, err := s.checkReply(ctx, threadID)
	if err != nil {
		return err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return ErrEmptyReplyBody
	}
	if err := validateBody(body); err != nil {
		return err
	}
	return s.forum.store.CreateReply(ctx, threadID, user.ID, body)
}

func (s *Session) DeleteReply(ctx context.Context, id int) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	reply, err := s.forum.store.GetReplyByID(ctx, id)
	if err != nil {
		return err
	}
	if !reply.CanDelete(user) {
		return ErrPermissionDenied
	}
	return s.forum.store.DeleteReply(ctx, id)
}
