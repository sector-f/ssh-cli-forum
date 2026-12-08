package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestDeletingThreadsAndReplies(t *testing.T) {
	store := openTestStore(t) // 1 alice, 2 bob, 3 admin
	defer store.Close()
	ctx := context.Background()
	if err := store.CreateBoard(ctx, "general", "General", ""); err != nil {
		t.Fatal(err)
	}
	board, err := store.GetBoardBySlug(ctx, "general")
	if err != nil {
		t.Fatal(err)
	}
	alice := service.NewForum(store).Session(1)
	bob := service.NewForum(store).Session(2)
	admin := service.NewForum(store).Session(3)

	for _, test := range []struct {
		name    string
		session *service.Session
		want    error
	}{
		{name: "author", session: alice},
		{name: "administrator", session: admin},
		{name: "other member", session: bob, want: service.ErrPermissionDenied},
	} {
		t.Run(test.name, func(t *testing.T) {
			threadID, err := alice.CreateThread(ctx, board.ID, "Thread", "Body")
			if err != nil {
				t.Fatal(err)
			}
			if err := alice.CreateReply(ctx, threadID, "A reply"); err != nil {
				t.Fatal(err)
			}
			replies, err := store.ListReplies(ctx, threadID)
			if err != nil || len(replies) != 1 {
				t.Fatalf("ListReplies() = %+v, %v", replies, err)
			}
			if err := test.session.DeleteReply(ctx, replies[0].ID); !errors.Is(err, test.want) {
				t.Errorf("DeleteReply() error = %v, want %v", err, test.want)
			}
			if err := test.session.DeleteThread(ctx, threadID); !errors.Is(err, test.want) {
				t.Errorf("DeleteThread() error = %v, want %v", err, test.want)
			}
			if test.want == nil {
				if _, err := test.session.Thread(ctx, threadID); !errors.Is(err, service.ErrThreadNotFound) {
					t.Errorf("reading the deleted thread: error = %v, want %v", err, service.ErrThreadNotFound)
				}
			}
		})
	}
}

func TestDeletingAReplyDoesNotBumpTheThread(t *testing.T) {
	store := openTestStore(t) // 1 alice, 2 bob, 3 admin
	defer store.Close()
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
	if err := store.CreateReply(ctx, threadID, 2, "A reply"); err != nil {
		t.Fatal(err)
	}
	replies, err := store.ListReplies(ctx, threadID)
	if err != nil || len(replies) != 1 {
		t.Fatalf("ListReplies() = %+v, %v", replies, err)
	}
	// Timestamps are whole seconds, so set a past one instead of waiting.
	const past = 1_000_000
	if _, err := store.db.ExecContext(ctx, "UPDATE threads SET last_activity_at = ? WHERE id = ?", past, threadID); err != nil {
		t.Fatal(err)
	}

	if err := store.DeleteReply(ctx, replies[0].ID); err != nil {
		t.Fatal(err)
	}
	var got int64
	if err := store.db.QueryRowContext(ctx, "SELECT last_activity_at FROM threads WHERE id = ?", threadID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != past {
		t.Errorf("last_activity_at = %d after deleting a reply, want %d", got, past)
	}
	if err := store.DeleteReply(ctx, replies[0].ID); !errors.Is(err, service.ErrReplyNotFound) {
		t.Errorf("deleting a deleted reply: error = %v, want ErrReplyNotFound", err)
	}
}
