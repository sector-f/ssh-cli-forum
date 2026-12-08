package shell

import (
	"slices"
	"strings"
	"testing"
)

func TestFreeTextKeepsWhatTheMemberTyped(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice, bob, admin := f.model("alice"), f.model("bob"), f.model("admin")
	for _, m := range []*shell{alice, bob, admin} {
		run(m, "cd /chat")
	}

	for _, line := range []string{`say I don't know`, `say it's  bob's "turn"`, `:waves at bob's cat`} {
		if got := run(alice, line); got != "" {
			t.Errorf("%s printed %q, want nothing", line, got)
		}
	}
	run(alice, `place-item lamp It's a "brass" lamp.`)
	run(admin, `describe Everyone's welcome.`)

	// Leaving waits until bob's events have been printed.
	bob.leaveRoom()
	events := takeEvents(bob)
	lines := strings.Split(events, "\n")
	for _, want := range []string{`alice: I don't know`, `alice: it's  bob's "turn"`, `* alice waves at bob's cat`} {
		if !slices.Contains(lines, want) {
			t.Errorf("bob's events lack the line %q:\n%s", want, events)
		}
	}
	if got, want := run(admin, "examine lamp"), `It's a "brass" lamp.`; !strings.Contains(got, want) {
		t.Errorf("examine lamp is missing %q:\n%s", want, got)
	}
	if got, want := run(admin, "look"), `Everyone's welcome.`; !strings.Contains(got, want) {
		t.Errorf("look is missing %q:\n%s", want, got)
	}
}
