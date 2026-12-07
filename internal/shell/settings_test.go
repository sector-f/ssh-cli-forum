package shell

import (
	"strings"
	"testing"
)

func TestConfigTimezoneChangesHowTimesAreShown(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice := f.model("alice")

	if got := run(alice, "config show"); got != "Time zone: UTC" {
		t.Errorf("config show = %q, want the default zone", got)
	}
	if got := run(alice, "show /users/alice"); !strings.Contains(got, "UTC\n") {
		t.Errorf("profile before choosing a zone:\n%s", got)
	}

	if got := run(alice, "config timezone America/New_York"); got != "Times are now shown in America/New_York." {
		t.Errorf("config timezone = %q", got)
	}
	if got := run(alice, "config show"); got != "Time zone: America/New_York" {
		t.Errorf("config show = %q", got)
	}
	joined := lineWithPrefix(run(alice, "show /users/alice"), "Joined: ")
	if !strings.HasSuffix(joined, " EST") && !strings.HasSuffix(joined, " EDT") {
		t.Errorf("Joined line = %q, want it to end in EST or EDT", joined)
	}

	// Another member's zone is their own.
	bob := f.model("bob")
	if got := lineWithPrefix(run(bob, "show /users/alice"), "Joined: "); !strings.HasSuffix(got, " UTC") {
		t.Errorf("bob sees Joined line %q, want UTC", got)
	}
}

func TestConfigTimezoneRejectsUnknownZones(t *testing.T) {
	alice := newTestForum(t, "alice").model("alice")
	for _, zone := range []string{"Nowhere/Land", "Local"} {
		got := run(alice, "config timezone "+zone)
		if !strings.Contains(got, "unknown time zone") {
			t.Errorf("config timezone %s printed %q", zone, got)
		}
	}
	if got := run(alice, "config show"); got != "Time zone: UTC" {
		t.Errorf("a refused change altered the zone: %q", got)
	}
}

func TestAnotherConnectionPicksUpANewTimeZoneOnItsNextCommand(t *testing.T) {
	f := newTestForum(t, "alice")
	first, second := f.model("alice"), f.model("alice")
	run(first, "config timezone Europe/London")
	joined := lineWithPrefix(run(second, "show /users/alice"), "Joined: ")
	if !strings.HasSuffix(joined, " GMT") && !strings.HasSuffix(joined, " BST") {
		t.Errorf("second connection shows %q, want GMT or BST", joined)
	}
}

// lineWithPrefix returns the first line of text that starts with prefix.
func lineWithPrefix(text, prefix string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}
