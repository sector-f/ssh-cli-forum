package sqlite

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// timeLongAgo is before anything in a test database.
var timeLongAgo = time.Unix(1, 0)

func TestUnreadConversations(t *testing.T) {
	store := openTestStore(t) // 1 alice, 2 bob, 3 admin
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)
	alice, bob, admin := forum.Session(1), forum.Session(2), forum.Session(3)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	hello, err := bob.StartConversation(ctx, "alice", "Hello", "Hi alice")
	must(err)
	lunch, err := alice.StartConversation(ctx, "bob", "Lunch", "Lunch?")
	must(err)

	// unread lists the subjects alice has unread messages in.
	unread := func(session *service.Session) []string {
		t.Helper()
		listings, err := session.ListConversations(ctx)
		must(err)
		var subjects []string
		for _, listing := range listings {
			if listing.Unread {
				subjects = append(subjects, listing.Subject)
			}
		}
		return subjects
	}
	activity := func() int {
		t.Helper()
		got, err := alice.ActivitySince(ctx, timeLongAgo)
		must(err)
		return got.Conversations
	}

	// Bob wrote to alice, so it is unread for her; alice's own message is not
	// unread for her, but is for bob.
	if got := unread(alice); !reflect.DeepEqual(got, []string{"Hello"}) {
		t.Errorf("alice's unread = %v, want [Hello]", got)
	}
	if got := unread(bob); !reflect.DeepEqual(got, []string{"Lunch"}) {
		t.Errorf("bob's unread = %v, want [Lunch]", got)
	}
	if activity() != 1 {
		t.Errorf("alice's unread conversations = %d, want 1", activity())
	}

	// Reading clears it for the reader only.
	must(alice.MarkConversationRead(ctx, hello))
	if got := unread(alice); len(got) != 0 {
		t.Errorf("alice's unread after reading = %v, want none", got)
	}
	if got := unread(bob); !reflect.DeepEqual(got, []string{"Lunch"}) {
		t.Errorf("bob's unread changed when alice read: %v", got)
	}
	if activity() != 0 {
		t.Errorf("alice's unread conversations after reading = %d, want 0", activity())
	}

	// A new message from the other member makes it unread again. Sending a message
	// of her own doesn't mark the conversation read.
	must(bob.SendMessage(ctx, hello, "Are you there?"))
	if got := unread(alice); !reflect.DeepEqual(got, []string{"Hello"}) {
		t.Errorf("alice's unread after a new message = %v, want [Hello]", got)
	}
	must(alice.SendMessage(ctx, hello, "Yes"))
	if got := unread(alice); !reflect.DeepEqual(got, []string{"Hello"}) {
		t.Errorf("alice's unread after replying = %v, want [Hello]", got)
	}
	must(alice.MarkConversationRead(ctx, hello))
	must(alice.SendMessage(ctx, lunch, "Noon?"))
	if got := unread(alice); len(got) != 0 {
		t.Errorf("alice's own messages made a conversation unread: %v", got)
	}

	// MarkConversationRead refuses a conversation that belongs to other members,
	// and a conversation that does not exist.
	for _, id := range []int{hello, 99} {
		if err := admin.MarkConversationRead(ctx, id); !errors.Is(err, service.ErrConversationNotFound) {
			t.Errorf("admin marking conversation %d: error = %v, want %v", id, err, service.ErrConversationNotFound)
		}
	}
}
