package shell

import (
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestConfigTimezoneChangesHowTimesAreShown(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice := f.model("alice")

	if got := lineWithPrefix(run(alice, "config show"), "Time zone: "); got != "Time zone: UTC" {
		t.Errorf("config show printed %q, want the default zone", got)
	}
	if got := run(alice, "show /users/alice"); !strings.Contains(got, "UTC\n") {
		t.Errorf("profile before choosing a zone:\n%s", got)
	}

	if got := run(alice, "config timezone America/New_York"); got != "Times are now shown in America/New_York." {
		t.Errorf("config timezone = %q", got)
	}
	if got := lineWithPrefix(run(alice, "config show"), "Time zone: "); got != "Time zone: America/New_York" {
		t.Errorf("config show printed %q", got)
	}
	joined := lineWithPrefix(run(alice, "show /users/alice"), "Joined: ")
	if !strings.HasSuffix(joined, " EST") && !strings.HasSuffix(joined, " EDT") {
		t.Errorf("Joined line = %q, want it to end in EST or EDT", joined)
	}

	// Each member's time zone applies only to that member.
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
	if got := lineWithPrefix(run(alice, "config show"), "Time zone: "); got != "Time zone: UTC" {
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

func TestConfigBioShowsOnTheProfileForOthers(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	alice, bob := f.model("alice"), f.model("bob")

	if got := run(alice, "config show"); !strings.Contains(got, "Bio: none. Type 'config bio' to write one.") {
		t.Errorf("config show before a bio:\n%s", got)
	}
	if got := run(bob, "show /users/alice"); strings.Contains(got, "\n\n") {
		t.Errorf("a profile without a bio has a blank line:\n%s", got)
	}

	got := runTyping(alice, "config bio", "I like lamps.", "A lot.\x1b[31m", ".")
	if !strings.Contains(got, "Write your bio. End it with a line that contains only '.'") || !strings.HasSuffix(got, "Bio saved.") {
		t.Errorf("config bio printed:\n%s", got)
	}
	profile := run(bob, "show /users/alice")
	if !strings.Contains(profile, "\n\nI like lamps.\nA lot.[31m") || strings.Contains(profile, "\x1b") {
		t.Errorf("bob sees the profile:\n%q", profile)
	}
	if got := run(alice, "config show"); !strings.Contains(got, "Bio:\nI like lamps.") {
		t.Errorf("config show after writing a bio:\n%s", got)
	}
	if got := run(bob, "config show"); strings.Contains(got, "lamps") {
		t.Errorf("bob's settings show alice's bio:\n%s", got)
	}
}

func TestConfigBioCancelAndRemove(t *testing.T) {
	f := newTestForum(t, "alice")
	alice := f.model("alice")
	runTyping(alice, "config bio", "Keep me.", ".")

	if got := runTyping(alice, "config bio", "Lost.", "/cancel"); !strings.HasSuffix(got, "Cancelled.") {
		t.Errorf("config bio then /cancel printed:\n%s", got)
	}
	if got := run(alice, "config show"); !strings.Contains(got, "Keep me.") || strings.Contains(got, "Lost.") {
		t.Errorf("cancel changed the bio:\n%s", got)
	}

	if got := runTyping(alice, "config bio", "."); !strings.HasSuffix(got, "Bio removed.") {
		t.Errorf("an empty bio printed:\n%s", got)
	}
	if got := run(alice, "config show"); !strings.Contains(got, "Bio: none.") {
		t.Errorf("config show after removing the bio:\n%s", got)
	}
}

func TestConfigBioTooLong(t *testing.T) {
	alice := newTestForum(t, "alice").model("alice")
	got := runTyping(alice, "config bio", strings.Repeat("x", service.MaxBioLength+1), ".")
	if !strings.HasSuffix(got, service.ErrBioTooLong.Error()) {
		t.Errorf("a long bio printed:\n%s", got)
	}
}
