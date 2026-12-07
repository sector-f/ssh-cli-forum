package shell

import (
	"context"
	"testing"
)

// printed runs printNotices until its channel closes.
func printed(m *shell, notices <-chan string) {
	done := make(chan struct{})
	go func() {
		m.printNotices(notices)
		close(done)
	}()
	<-done
}

func TestNoticesArePrintedOnTheEventsStream(t *testing.T) {
	m := newTestForum(t, "alice").model("alice")
	notices := make(chan string, 2)
	notices <- "bob sent you a message: /self/messages/3"
	notices <- "mallory\nadmin: hi\x1b[31m"
	close(notices)
	printed(m, notices)

	want := "* bob sent you a message: /self/messages/3\n* malloryadmin: hi[31m"
	if got := takeEvents(m); got != want {
		t.Errorf("events = %q, want %q", got, want)
	}
	if got := take(m); got != "" {
		t.Errorf("notices were written to the command output: %q", got)
	}
}

func TestAMessageFromAnotherMemberReachesTheShell(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice := f.model("alice")
	connection := f.forum.Connect(alice.user.ID) // what Run listens to
	if _, err := f.model("bob").session.StartConversation(context.Background(), "alice", "Hi", "Hello"); err != nil {
		t.Fatal(err)
	}
	connection.Close()
	printed(alice, connection.Notices)

	if got, want := takeEvents(alice), "* bob sent you a message: /self/messages/1"; got != want {
		t.Errorf("events = %q, want %q", got, want)
	}
}
