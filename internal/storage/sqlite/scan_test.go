package sqlite

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
)

func newScanTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "forum.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, err := store.db.Exec("INSERT INTO invites(code, created_at, expires_at) VALUES('inv', ?, ?)", nowText(), "9999-12-31T23:59:59Z"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO users(username, pubkey, invite_code, role, status, created_at, last_seen_at)
		VALUES('alice', x'01', 'inv', 'member', 'active', ?, ?)`, nowText(), nowText()); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestListUsersMatchesGetUserByID(t *testing.T) {
	store := newScanTestStore(t)
	ctx := context.Background()
	want, err := store.GetUserByID(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	users, err := store.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || !reflect.DeepEqual(users[0], want) {
		t.Fatalf("ListUsers = %+v, want [%+v]", users, want)
	}
}

func TestCommentReadsAgree(t *testing.T) {
	store := newScanTestStore(t)
	ctx := context.Background()
	if err := store.CreateBoardWithDetails(ctx, "general", "General", "", 0, 0); err != nil {
		t.Fatal(err)
	}
	board, err := store.GetBoardBySlug(ctx, "general")
	if err != nil {
		t.Fatal(err)
	}
	threadID, err := store.CreateThreadWithBody(ctx, "Topic", "Body", board.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateComment(ctx, threadID, 1, "reply"); err != nil {
		t.Fatal(err)
	}
	comments, _, err := store.ListCommentsPage(ctx, threadID, 1, 10)
	if err != nil || len(comments) == 0 {
		t.Fatalf("ListCommentsPage: %v, %d comments", err, len(comments))
	}
	for _, listed := range comments {
		got, err := store.GetCommentByID(ctx, listed.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, listed) {
			t.Fatalf("GetCommentByID = %+v, listed = %+v", got, listed)
		}
	}
}
