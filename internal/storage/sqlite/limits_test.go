package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestTitleAndBodyLimits(t *testing.T) {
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
	threadID, err := alice.CreateThread(ctx, board.ID, "Thread", "Body")
	if err != nil {
		t.Fatal(err)
	}
	conversationID, err := alice.StartConversation(ctx, "bob", "Subject", "Message")
	if err != nil {
		t.Fatal(err)
	}

	// "é" is two bytes, so these lengths count characters, not bytes.
	title := func(n int) string { return strings.Repeat("é", n) }
	body := func(n int) string { return strings.Repeat("é", n) }
	atTitle, overTitle := title(service.MaxTitleLength), title(service.MaxTitleLength+1)
	atBody, overBody := body(service.MaxBodyLength), body(service.MaxBodyLength+1)

	for _, test := range []struct {
		name string
		do   func(title, body string) error
	}{
		{"thread", func(title, body string) error {
			_, err := alice.CreateThread(ctx, board.ID, title, body)
			return err
		}},
		{"reply", func(_, body string) error { return alice.CreateReply(ctx, threadID, body) }},
		{"conversation", func(title, body string) error {
			_, err := alice.StartConversation(ctx, "bob", title, body)
			return err
		}},
		{"message", func(_, body string) error { return alice.SendMessage(ctx, conversationID, body) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			hasTitle := test.name == "thread" || test.name == "conversation"
			if err := test.do(atTitle, atBody); err != nil {
				t.Errorf("a title and body at the limit: %v", err)
			}
			if err := test.do("Title", overBody); !errors.Is(err, service.ErrBodyTooLong) {
				t.Errorf("a body one over the limit: error = %v, want %v", err, service.ErrBodyTooLong)
			}
			if hasTitle {
				if err := test.do(overTitle, "Body"); !errors.Is(err, service.ErrTitleTooLong) {
					t.Errorf("a title one over the limit: error = %v, want %v", err, service.ErrTitleTooLong)
				}
			}
		})
	}
}

func TestValidateTitle(t *testing.T) {
	for _, test := range []struct {
		title string
		want  error
	}{
		{"A title", nil},
		{"  padded  ", nil},
		{strings.Repeat("a", service.MaxTitleLength) + "   ", nil}, // spaces don't count
		{strings.Repeat("a", service.MaxTitleLength+1), service.ErrTitleTooLong},
		{"", service.ErrEmptyThreadTitle},
		{"   ", service.ErrEmptyThreadTitle},
	} {
		if err := service.ValidateTitle(test.title); !errors.Is(err, test.want) {
			t.Errorf("ValidateTitle(%.20q) = %v, want %v", test.title, err, test.want)
		}
	}
}
