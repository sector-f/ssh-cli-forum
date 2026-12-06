package service

import (
	"context"
	"strings"
)

func (s *Session) ListBoards(ctx context.Context) ([]BoardListing, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	return s.forum.store.ListBoards(ctx)
}

// Board loads a board together with its permission rules, so the result can
// answer CanPost.
func (s *Session) Board(ctx context.Context, id int) (Board, error) {
	if _, err := s.actor(ctx); err != nil {
		return Board{}, err
	}
	return s.board(ctx, id)
}

func (s *Session) board(ctx context.Context, id int) (Board, error) {
	board, err := s.forum.store.GetBoardByID(ctx, id)
	if err != nil {
		return Board{}, err
	}
	board.rules, err = s.forum.store.RulesFor(ctx, boardPermissions.ObjectType, id)
	if err != nil {
		return Board{}, err
	}
	return board, nil
}

func (s *Session) BoardBySlug(ctx context.Context, slug string) (Board, error) {
	if _, err := s.actor(ctx); err != nil {
		return Board{}, err
	}
	board, err := s.forum.store.GetBoardBySlug(ctx, slug)
	if err != nil {
		return Board{}, err
	}
	return s.board(ctx, board.ID)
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

// Thread loads a topic together with its permission rules, so the result can
// answer CanPost.
func (s *Session) Thread(ctx context.Context, id int) (Thread, error) {
	if _, err := s.actor(ctx); err != nil {
		return Thread{}, err
	}
	return s.thread(ctx, id)
}

func (s *Session) thread(ctx context.Context, id int) (Thread, error) {
	thread, err := s.forum.store.GetThreadByID(ctx, id)
	if err != nil {
		return Thread{}, err
	}
	thread.rules, err = s.forum.store.RulesFor(ctx, topicPermissions.ObjectType, id)
	if err != nil {
		return Thread{}, err
	}
	return thread, nil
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
	board, err := s.board(ctx, boardID)
	if err != nil {
		return User{}, err
	}
	if board.Status == BoardArchived {
		return User{}, ErrBoardArchived // archived boards accept nothing
	}
	if err := board.CanPost(user); err != nil {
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
	title = strings.TrimSpace(title)
	if title == "" {
		return 0, ErrEmptyThreadTitle
	}
	return s.forum.store.CreateThreadWithBody(ctx, title, body, boardID, user.ID)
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
	thread, err := s.thread(ctx, threadID)
	if err != nil {
		return User{}, err
	}
	board, err := s.board(ctx, thread.BoardID)
	if err != nil {
		return User{}, err
	}
	if board.Status == BoardArchived {
		return User{}, ErrBoardArchived
	}
	if err := board.CanPost(user); err != nil {
		return User{}, err
	}
	if err := thread.CanPost(user); err != nil {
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
	if err := thread.CanDelete(user); err != nil {
		return err
	}
	if err := s.forum.store.DeleteThread(ctx, id); err != nil {
		return err
	}
	return s.forum.store.DeleteRules(ctx, topicPermissions.ObjectType, id)
}

func (s *Session) ListComments(ctx context.Context, threadID int) ([]Comment, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	return s.forum.store.ListComments(ctx, threadID)
}

// CreateComment adds a reply by the actor.
func (s *Session) CreateComment(ctx context.Context, threadID int, body string) error {
	user, err := s.checkReply(ctx, threadID)
	if err != nil {
		return err
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return ErrEmptyCommentBody
	}
	return s.forum.store.CreateComment(ctx, threadID, user.ID, body)
}

func (s *Session) DeleteComment(ctx context.Context, id int) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	comment, err := s.forum.store.GetCommentByID(ctx, id)
	if err != nil {
		return err
	}
	if err := comment.CanDelete(user); err != nil {
		return err
	}
	return s.forum.store.DeleteComment(ctx, id)
}
