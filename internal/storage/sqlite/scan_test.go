package sqlite

import (
	"context"
	"reflect"
	"testing"
)

func newScanTestStore(t *testing.T) *Store {
	t.Helper()
	store := openHandles(t, 1)[0]
	if _, err := store.db.Exec("INSERT INTO invites(code, created_at, expires_at) VALUES('inv', ?, ?)", now(), farFuture.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO users(username, pubkey, invite_code, role, status, created_at, last_seen_at)
		VALUES('alice', x'01', 'inv', 'member', 'active', ?, ?)`, now(), now()); err != nil {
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

func TestReplyReadsAgree(t *testing.T) {
	store := newScanTestStore(t)
	ctx := context.Background()
	if err := store.CreateBoard(ctx, "general", "General", ""); err != nil {
		t.Fatal(err)
	}
	board, err := store.GetBoardBySlug(ctx, "general")
	if err != nil {
		t.Fatal(err)
	}
	threadID, err := store.CreateThreadWithBody(ctx, "Thread", "Body", board.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateReply(ctx, threadID, 1, "reply"); err != nil {
		t.Fatal(err)
	}
	replies, err := store.ListReplies(ctx, threadID)
	if err != nil || len(replies) == 0 {
		t.Fatalf("ListReplies: %v, %d replies", err, len(replies))
	}
	for _, listed := range replies {
		got, err := store.GetReplyByID(ctx, listed.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, listed) {
			t.Fatalf("GetReplyByID = %+v, listed = %+v", got, listed)
		}
	}
}

// Every query that embeds a user (thread and reply authors) must project it the
// same way as GetUserByID; this fails if one of them drifts from userColumns.
func TestEmbeddedAuthorsMatchGetUserByID(t *testing.T) {
	store := newScanTestStore(t)
	ctx := context.Background()
	want, err := store.GetUserByID(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateBoard(ctx, "general", "General", ""); err != nil {
		t.Fatal(err)
	}
	board, err := store.GetBoardBySlug(ctx, "general")
	if err != nil {
		t.Fatal(err)
	}
	threadID, err := store.CreateThreadWithBody(ctx, "Thread", "Body", board.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateReply(ctx, threadID, 1, "reply"); err != nil {
		t.Fatal(err)
	}

	thread, err := store.GetThreadByID(ctx, threadID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(thread.Author, want) {
		t.Errorf("thread author = %+v, want %+v", thread.Author, want)
	}
	recent, err := store.RecentThreads(ctx, 10)
	if err != nil || len(recent) != 1 {
		t.Fatalf("RecentThreads: %v, %d threads", err, len(recent))
	}
	if !reflect.DeepEqual(recent[0].Author, want) {
		t.Errorf("recent thread author = %+v, want %+v", recent[0].Author, want)
	}
	if recent[0].BoardSlug != "general" {
		t.Errorf("recent thread board slug = %q, want %q", recent[0].BoardSlug, "general")
	}

	replies, err := store.ListReplies(ctx, threadID)
	if err != nil || len(replies) != 1 {
		t.Fatalf("ListReplies: %v, %d replies", err, len(replies))
	}
	if !reflect.DeepEqual(replies[0].Author, want) {
		t.Errorf("reply author = %+v, want %+v", replies[0].Author, want)
	}
}
