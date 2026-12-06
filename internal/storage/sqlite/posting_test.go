package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

var nobody = service.AudienceRule{Base: service.AudienceNobody}

func TestPostingRules(t *testing.T) {
	store := openWorldAuthorizationStore(t) // 1 alice, 2 bob, 3 admin
	defer store.Close()
	ctx := context.Background()
	if err := store.CreateBoardWithDetails(ctx, "general", "General", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	board, err := store.GetBoardBySlug(ctx, "general")
	if err != nil {
		t.Fatal(err)
	}
	member := service.NewSession(1, store, store, store)
	admin := service.NewSession(3, store, store, store)

	post := func(session *service.Session, actorID int) error {
		_, err := session.CreateThreadWithBody(ctx, "Topic", "Body", board.ID, actorID)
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
		id, err := member.CreateThreadWithBody(ctx, "Topic", "Body", board.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	setRule := func(objectType string, id int, rule service.AudienceRule) {
		t.Helper()
		if err := store.SetRule(ctx, objectType, id, "post", rule); err != nil {
			t.Fatal(err)
		}
	}

	// No rule: a member posts topics and replies.
	locked := newThread()
	check("default reply", member.CreateComment(ctx, locked, 1, "Reply"), nil)

	// A locked topic is admins-only, and only that topic.
	setRule("topic", locked, nobody)
	check("member reply to locked topic", member.CreateComment(ctx, locked, 1, "Reply"), service.ErrTopicLocked)
	check("admin reply to locked topic", admin.CreateComment(ctx, locked, 3, "Reply"), nil)
	open := newThread()
	check("reply to another topic", member.CreateComment(ctx, open, 1, "Reply"), nil)

	// A closed board is admins-only, for new topics and for replies.
	setRule("board", board.ID, nobody)
	check("member topic on closed board", post(member, 1), service.ErrBoardClosed)
	check("member reply on closed board", member.CreateComment(ctx, open, 1, "Reply"), service.ErrBoardClosed)
	check("admin topic on closed board", post(admin, 3), nil)
	check("admin reply on closed board", admin.CreateComment(ctx, open, 3, "Reply"), nil)
	setRule("board", board.ID, service.AudienceRule{})

	// An archived board takes nothing, even from an admin.
	if err := store.SetBoardStatus(ctx, "general", service.BoardArchived); err != nil {
		t.Fatal(err)
	}
	check("member topic on archived board", post(member, 1), service.ErrBoardArchived)
	check("admin topic on archived board", post(admin, 3), service.ErrBoardArchived)
	check("admin reply on archived board", admin.CreateComment(ctx, open, 3, "Reply"), service.ErrBoardArchived)

	// Deleting a topic removes its rules.
	if err := admin.DeleteThread(ctx, locked); err != nil {
		t.Fatal(err)
	}
	rules, err := store.RulesFor(ctx, "topic", locked)
	if err != nil || len(rules) != 0 {
		t.Fatalf("rules after deleting the topic = %+v, %v, want none", rules, err)
	}
}

func TestReadOnlyBoardsBecomePostRules(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	provider, err := store.migrationProvider()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 7); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"open", "frozen"} {
		if err := store.CreateBoardWithDetails(ctx, slug, slug, "", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetBoardStatus(ctx, "frozen", service.BoardReadOnly); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}

	for slug, want := range map[string]bool{"open": true, "frozen": false} {
		board, err := store.GetBoardBySlug(ctx, slug)
		if err != nil {
			t.Fatal(err)
		}
		rules, err := store.RulesFor(ctx, "board", board.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := rules["post"].Allows(1); got != want {
			t.Errorf("%s board: members may post = %t, want %t", slug, got, want)
		}
	}
}
