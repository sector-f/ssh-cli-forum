package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestDeletingThreadsAndComments(t *testing.T) {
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
	alice := service.NewSession(1, store, store, store)
	bob := service.NewSession(2, store, store, store)
	admin := service.NewSession(3, store, store, store)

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
			threadID, err := alice.CreateThreadWithBody(ctx, "Topic", "Body", board.ID, 1)
			if err != nil {
				t.Fatal(err)
			}
			if err := alice.CreateComment(ctx, threadID, 1, "A reply"); err != nil {
				t.Fatal(err)
			}
			comments, _, err := store.ListCommentsPage(ctx, threadID, 1, 20)
			if err != nil || len(comments) != 1 {
				t.Fatalf("ListCommentsPage() = %+v, %v", comments, err)
			}
			if err := test.session.DeleteComment(ctx, comments[0].ID); !errors.Is(err, test.want) {
				t.Errorf("DeleteComment() error = %v, want %v", err, test.want)
			}
			if err := test.session.DeleteThread(ctx, threadID); !errors.Is(err, test.want) {
				t.Errorf("DeleteThread() error = %v, want %v", err, test.want)
			}
		})
	}
}
