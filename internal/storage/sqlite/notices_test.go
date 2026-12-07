package sqlite

import (
	"context"
	"fmt"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// noticeOn returns a notice waiting on the connection, if there is one.
func noticeOn(c *service.Connection) (string, bool) {
	select {
	case notice := <-c.Notices:
		return notice, true
	default:
		return "", false
	}
}

func TestMessagesNotifyEveryConnectionOfTheOtherMember(t *testing.T) {
	store := openTestStore(t) // 1 alice, 2 bob, 3 admin
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)
	alice, bob := forum.Session(1), forum.Session(2)
	firstOfAlice, secondOfAlice, bobsConnection := forum.Connect(1), forum.Connect(1), forum.Connect(2)
	defer firstOfAlice.Close()
	defer secondOfAlice.Close()
	defer bobsConnection.Close()

	id, err := bob.StartConversation(ctx, "alice", "Hello", "Hi alice")
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("bob sent you a message: /self/messages/%d", id)
	for name, connection := range map[string]*service.Connection{"first": firstOfAlice, "second": secondOfAlice} {
		if got, ok := noticeOn(connection); !ok || got != want {
			t.Errorf("alice's %s connection got %q (%t), want %q", name, got, ok, want)
		}
	}
	if got, ok := noticeOn(bobsConnection); ok {
		t.Errorf("the sender was told %q", got)
	}

	if err := alice.SendMessage(ctx, id, "Hi bob"); err != nil {
		t.Fatal(err)
	}
	want = fmt.Sprintf("alice sent you a message: /self/messages/%d", id)
	if got, ok := noticeOn(bobsConnection); !ok || got != want {
		t.Errorf("bob's connection got %q (%t), want %q", got, ok, want)
	}
	for name, connection := range map[string]*service.Connection{"first": firstOfAlice, "second": secondOfAlice} {
		if got, ok := noticeOn(connection); ok {
			t.Errorf("alice's %s connection was told about her own message: %q", name, got)
		}
	}
}

func TestANoticeForAFullBufferIsDropped(t *testing.T) {
	store := openTestStore(t)
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)
	bob := forum.Session(2)
	reader, neverRead := forum.Connect(1), forum.Connect(1)
	defer reader.Close()
	defer neverRead.Close()

	id, err := bob.StartConversation(ctx, "alice", "Hello", "Hi alice")
	if err != nil {
		t.Fatal(err)
	}
	// Sending would block if a full buffer made it wait.
	for i := 0; i < 40; i++ {
		if err := bob.SendMessage(ctx, id, "Again"); err != nil {
			t.Fatal(err)
		}
		noticeOn(reader) // this one keeps up
	}
	if got := len(neverRead.Notices); got != cap(neverRead.Notices) || got != 16 {
		t.Errorf("a connection that never read has %d notices waiting, want a full 16", got)
	}
	// Reading makes room again.
	noticeOn(neverRead)
	if err := bob.SendMessage(ctx, id, "One more"); err != nil {
		t.Fatal(err)
	}
	if got := len(neverRead.Notices); got != 16 {
		t.Errorf("after reading one and sending one there are %d notices waiting, want 16", got)
	}
}

func TestClosingAConnectionClosesItsNotices(t *testing.T) {
	store := openTestStore(t)
	defer store.Close()
	ctx := context.Background()
	forum := service.NewForum(store)
	bob := forum.Session(2)
	connection := forum.Connect(1)

	id, err := bob.StartConversation(ctx, "alice", "Hello", "Hi alice")
	if err != nil {
		t.Fatal(err)
	}
	connection.Close()
	connection.Close() // harmless
	if _, ok := <-connection.Notices; !ok {
		t.Fatal("the notice sent before Close was lost")
	}
	if _, ok := <-connection.Notices; ok {
		t.Error("Notices stayed open after Close")
	}
	// Writing to a member whose connection has closed doesn't panic.
	if err := bob.SendMessage(ctx, id, "Anyone?"); err != nil {
		t.Fatal(err)
	}
}
