package shell

import (
	"context"
	"testing"
	"time"
)

// welcomeFor returns what serve prints to a member before their first command.
func welcomeFor(m *shell, lastSeen time.Time) string {
	m.lastSeen = lastSeen
	m.serve(context.Background(), func(string) {})
	return take(m)
}

func TestWelcomeForAFirstVisit(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	addBoard(t, f, 1, 1) // there is activity, but alice has never been here
	want := "Welcome, alice.\nType 'help' to see what you can do."
	if got := welcomeFor(f.model("alice"), time.Time{}); got != want {
		t.Errorf("welcome =\n%s\nwant\n%s", got, want)
	}
}

func TestWelcomeWhenNothingIsNew(t *testing.T) {
	f := newTestForum(t, "alice")
	want := "Welcome back, alice.\nNothing new since you were last here.\nType 'help' to see what you can do."
	if got := welcomeFor(f.model("alice"), time.Now().Add(time.Hour)); got != want {
		t.Errorf("welcome =\n%s\nwant\n%s", got, want)
	}
}

func TestWelcomeSaysWhatIsNewAndWhoIsInChat(t *testing.T) {
	f := newTestForum(t, "alice", "bob", "carol")
	addBoard(t, f, 1, 1) // alice starts a thread, bob replies
	bob, carol := f.model("bob"), f.model("carol")
	runTyping(bob, "msg carol", "Hi", "Hello carol", ".")
	run(bob, "cd /chat")
	run(carol, "cd /chat")

	want := "Welcome back, carol.\n" +
		"Since you were last here: 1 new thread, 1 reply, and 1 conversation with new messages.\n" +
		"bob is in /chat now.\n" +
		"Type 'help' to see what you can do."
	if got := welcomeFor(f.model("carol"), time.Unix(1, 0)); got != want {
		t.Errorf("welcome =\n%s\nwant\n%s", got, want)
	}
}

func TestWelcomeLeavesOutRoomsTheMemberMayNotEnter(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	admin, bob := f.model("admin"), f.model("bob")
	run(bob, "cd /chat")
	run(admin, "cd /chat")
	run(admin, "access enter only bob") // alice may no longer enter

	want := "Welcome back, alice.\nNothing new since you were last here.\nType 'help' to see what you can do."
	if got := welcomeFor(f.model("alice"), time.Now().Add(time.Hour)); got != want {
		t.Errorf("welcome =\n%s\nwant\n%s", got, want)
	}
}

func TestWelcomeDoesNotListTheMemberInChat(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice, bob := f.model("alice"), f.model("bob")
	run(bob, "cd /chat") // bob's first connection
	run(alice, "cd /chat")

	// bob's second connection is told about alice, but not about bob.
	want := "Welcome, bob.\nalice is in /chat now.\nType 'help' to see what you can do."
	if got := welcomeFor(f.model("bob"), time.Time{}); got != want {
		t.Errorf("welcome =\n%s\nwant\n%s", got, want)
	}

	// After alice leaves, only bob's first connection is in the chat room, so
	// the welcome names nobody.
	run(alice, "cd /")
	want = "Welcome, bob.\nType 'help' to see what you can do."
	if got := welcomeFor(f.model("bob"), time.Time{}); got != want {
		t.Errorf("welcome =\n%s\nwant\n%s", got, want)
	}
}

func TestJoinList(t *testing.T) {
	for _, test := range []struct {
		items []string
		want  string
	}{
		{nil, ""},
		{[]string{"a"}, "a"},
		{[]string{"a", "b"}, "a and b"},
		{[]string{"a", "b", "c"}, "a, b, and c"},
	} {
		if got := joinList(test.items); got != test.want {
			t.Errorf("joinList(%v) = %q, want %q", test.items, got, test.want)
		}
	}
}
