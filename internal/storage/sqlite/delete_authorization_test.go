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
			threadID, err := alice.CreateThread(ctx, board.ID, "Topic", "Body")
			if err != nil {
				t.Fatal(err)
			}
			if err := alice.CreateComment(ctx, threadID, "A reply"); err != nil {
				t.Fatal(err)
			}
			comments, err := store.ListComments(ctx, threadID)
			if err != nil || len(comments) != 1 {
				t.Fatalf("ListComments() = %+v, %v", comments, err)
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
