package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

var nobody = service.Rule{Base: service.AudienceNobody}

func TestPostingRules(t *testing.T) {
	store := openWorldAuthorizationStore(t) // 1 alice, 2 bob, 3 admin
	defer store.Close()
	ctx := context.Background()
	if err := store.CreateBoard(ctx, "general", "General", ""); err != nil {
		t.Fatal(err)
	}
	board, err := store.GetBoardBySlug(ctx, "general")
	if err != nil {
		t.Fatal(err)
	}
	member := service.NewForum(store).Session(1)
	admin := service.NewForum(store).Session(3)

	post := func(session *service.Session) error {
		_, err := session.CreateThread(ctx, board.ID, "Thread", "Body")
		return err
	}
	check := func(what string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Errorf("%s: error = %v, want %v", what, err, want)
		}
	}
	newThread := func() int {
		t.Helper()
		id, err := member.CreateThread(ctx, board.ID, "Thread", "Body")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	setRule := func(objectType string, id int, rule service.Rule) {
		t.Helper()
		if err := store.SetRule(ctx, objectType, id, "post", rule); err != nil {
			t.Fatal(err)
		}
	}

	// No rule: a member posts threads and replies.
	locked := newThread()
	check("default reply", member.CreateReply(ctx, locked, "Reply"), nil)

	// A locked thread is admins-only, and only that thread.
	setRule("thread", locked, nobody)
	check("member reply to locked thread", member.CreateReply(ctx, locked, "Reply"), service.ErrThreadLocked)
	check("admin reply to locked thread", admin.CreateReply(ctx, locked, "Reply"), nil)
	open := newThread()
	check("reply to another thread", member.CreateReply(ctx, open, "Reply"), nil)

	// A closed board is admins-only, for new threads and for replies.
	setRule("board", board.ID, nobody)
	check("member thread on closed board", post(member), service.ErrBoardClosed)
	check("member reply on closed board", member.CreateReply(ctx, open, "Reply"), service.ErrBoardClosed)
	check("admin thread on closed board", post(admin), nil)
	check("admin reply on closed board", admin.CreateReply(ctx, open, "Reply"), nil)
	setRule("board", board.ID, service.Rule{})

	// An archived board takes nothing, even from an admin.
	if err := store.SetBoardStatus(ctx, "general", service.BoardArchived); err != nil {
		t.Fatal(err)
	}
	check("member thread on archived board", post(member), service.ErrBoardArchived)
	check("admin thread on archived board", post(admin), service.ErrBoardArchived)
	check("admin reply on archived board", admin.CreateReply(ctx, open, "Reply"), service.ErrBoardArchived)

	// Deleting a thread removes its rules.
	if err := admin.DeleteThread(ctx, locked); err != nil {
		t.Fatal(err)
	}
	rule, err := store.Rule(ctx, "thread", locked, "post")
	if err != nil || rule.Base != service.AudienceEveryone || len(rule.Exceptions) != 0 {
		t.Fatalf("rule after deleting the thread = %+v, %v, want none", rule, err)
	}
}
