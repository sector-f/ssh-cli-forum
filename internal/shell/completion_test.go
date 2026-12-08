package shell

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestPathCompletionOnTheRealTree(t *testing.T) {
	f := newTestForum(t, "alice", "alicia", "bob")
	_, threadID := addBoard(t, f, 1, 0)
	m := f.model("alice")
	cands := func(word string) []string {
		return candidateNames(m.completionOptions(context.Background(), []string{"cd"}, word))
	}
	expect := func(word string, want ...string) {
		t.Helper()
		if got := cands(word); !reflect.DeepEqual(got, want) {
			t.Errorf("completing %q at %s = %v, want %v", word, m.location.Path(), got, want)
		}
	}

	expect("users/al", "users/alice/", "users/alicia/")
	expect("/users/al", "/users/alice/", "/users/alicia/")
	run(m, "cd /users")
	expect("al", "alice/", "alicia/")
	run(m, fmt.Sprintf("cd /boards/general/%d", threadID))
	expect("..", "..")
}

func TestCommandArgumentPositionHandlesOptionalAndVariadicArguments(t *testing.T) {
	cmd := command{Arguments: []commandArgument{
		argument("name", "Name."),
		optionalArgument("description", "Description."),
		{Name: "tags", Variadic: true},
	}}
	for position, want := range map[int]string{0: "name", 1: "description", 2: "tags", 3: "tags", 4: "tags"} {
		got, ok := commandArgumentAt(cmd, position)
		if !ok || got.Name != want {
			t.Errorf("argument at position %d = %+v, %t; want %q", position, got, ok, want)
		}
	}
}

func TestMatchingCandidatesAreSortedUniqueAndCaseSensitive(t *testing.T) {
	got := candidateNames(matchingCompletionCandidates([]completionCandidate{
		{Value: "restore"}, {Value: "reply"}, {Value: "recent"}, {Value: "reply"}, {Value: "Remote"},
	}, "re"))
	want := []string{"recent", "reply", "restore"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("matchingCompletionCandidates() = %v, want %v", got, want)
	}
}

// candidateNames lists candidates as a member would see them: directories end in
// a slash.
func candidateNames(candidates []completionCandidate) []string {
	names := make([]string, len(candidates))
	for i, candidate := range candidates {
		names[i] = candidate.Value
		if candidate.IsDirectory {
			names[i] += "/"
		}
	}
	return names
}

func TestHelpCompletesAvailableCommandNames(t *testing.T) {
	member := &shell{user: service.User{Role: service.RoleMember}, location: rootNode()}
	got := candidateNames(member.completionOptions(context.Background(), []string{"help"}, ""))
	for _, want := range []string{"help", "ls", "cd"} {
		if !contains(got, want) {
			t.Errorf("member help completion is missing %q: %v", want, got)
		}
	}
	if contains(got, "board") {
		t.Errorf("member help completion offers admin-only command: %v", got)
	}

	admin := &shell{user: service.User{Role: service.RoleAdmin}, location: rootNode()}
	if got := candidateNames(admin.completionOptions(context.Background(), []string{"help"}, "")); !contains(got, "board") {
		t.Errorf("admin help completion is missing admin-only command: %v", got)
	}

	for _, name := range candidateNames(member.completionOptions(context.Background(), []string{"help"}, "c")) {
		if !strings.HasPrefix(name, "c") {
			t.Errorf("prefix %q completion returned %q", "c", name)
		}
	}
	if got := candidateNames(member.completionOptions(context.Background(), []string{"help"}, "c")); len(got) == 0 {
		t.Error("prefix completion returned nothing")
	}

	if got, want := candidateNames(member.completionOptions(context.Background(), []string{"?"}, "")), candidateNames(member.completionOptions(context.Background(), []string{"help"}, "")); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("alias completion = %v, want %v", got, want)
	}
}

func TestHelpCompletesAllowedSubcommandNames(t *testing.T) {
	admin := &shell{user: service.User{Role: service.RoleAdmin}, location: rootNode()}
	got := candidateNames(admin.completionOptions(context.Background(), []string{"help", "board"}, ""))
	for _, want := range []string{"create", "archive"} {
		if !contains(got, want) {
			t.Errorf("admin help board completion is missing %q: %v", want, got)
		}
	}
	if contains(got, "restore") {
		t.Errorf("help board completion offers a subcommand board does not define: %v", got)
	}
	if got, want := candidateNames(admin.completionOptions(context.Background(), []string{"help", "board"}, "arc")), []string{"archive"}; !reflect.DeepEqual(got, want) {
		t.Errorf("prefix completion = %v, want %v", got, want)
	}
	if got := candidateNames(admin.completionOptions(context.Background(), []string{"help", "ls"}, "")); len(got) != 0 {
		t.Errorf("command without subcommands completed %v", got)
	}
	if got := candidateNames(admin.completionOptions(context.Background(), []string{"help", "not-a-command"}, "")); len(got) != 0 {
		t.Errorf("unknown command completed %v", got)
	}

	member := &shell{user: service.User{Role: service.RoleMember}, location: rootNode()}
	if got := candidateNames(member.completionOptions(context.Background(), []string{"help", "board"}, "")); len(got) != 0 {
		t.Errorf("member completed admin-only subcommands %v", got)
	}
}

func TestCompleterOffersWhatToTypeNext(t *testing.T) {
	f := newTestForum(t, "alice", "alicia")
	check(t, f.store.CreateBoard(context.Background(), "general", "General", ""))
	c := completer{sh: f.model("alice"), ctx: context.Background()}
	complete := func(line string) (suffixes []string, typed int) {
		candidates, typed := c.Do([]rune(line), len([]rune(line)))
		for _, candidate := range candidates {
			suffixes = append(suffixes, string(candidate))
		}
		return suffixes, typed
	}

	for _, test := range []struct {
		line     string
		suffixes []string
		typed    int
	}{
		{"hel", []string{"p "}, 3},
		{"cd /bo", []string{"ards/"}, 3},
		{"cd /boards/ge", []string{"neral/"}, 10},
		{"msg al", []string{"ice ", "icia "}, 2},
		{"msg ", []string{"admin ", "alice ", "alicia "}, 0},
		{"HEL", nil, 3},      // matching is case-sensitive
		{`say "hel`, nil, 0}, // nothing is offered on a line with a quote
		{`cd a\ b`, nil, 0},  // or a backslash
		{"nosuchcommand", nil, 13},
	} {
		suffixes, typed := complete(test.line)
		if !reflect.DeepEqual(suffixes, test.suffixes) || (len(suffixes) > 0 && typed != test.typed) {
			t.Errorf("complete(%q) = %q, %d; want %q, %d", test.line, suffixes, typed, test.suffixes, test.typed)
		}
	}
	if candidates, _ := c.Do([]rune("hel"), 1); candidates != nil {
		t.Errorf("a cursor in the middle of the line was completed: %q", candidates)
	}
}

func TestTabCompletesTheWordAtTheEndOfTheLine(t *testing.T) {
	f := newTestForum(t, "alice", "alicia")
	check(t, f.store.CreateBoard(context.Background(), "general", "General", ""))

	for _, test := range []struct {
		name string
		line string
		key  rune
		want string // the new line, or "" if the line is left alone
		list string // what is printed above the prompt
	}{
		{"a command", "hel", '\t', "help ", ""},
		{"a directory", "cd /bo", '\t', "cd /boards/", ""},
		{"a directory below another", "cd /boards/ge", '\t', "cd /boards/general/", ""},
		{"the shared part of several names", "msg al", '\t', "msg alic", ""},
		{"several names with nothing more in common", "msg a", '\t', "", "admin  alice  alicia"},
		{"every command on an empty line", "", '\t', "", "help"},
		{"no candidate", "nosuchcommand", '\t', "", ""},
		{"matching is case-sensitive", "HEL", '\t', "", ""},
		{"a quote", `say "hel`, '\t', "", ""},
		{"a backslash", `cd a\ b`, '\t', "", ""},
		{"a key other than Tab", "hel", 'x', "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := f.model("alice")
			c := completer{sh: m, ctx: context.Background()}
			got, pos, ok := c.complete(test.line, len(test.line), test.key)
			if ok != (test.want != "") || got != test.want || (ok && pos != len(got)) {
				t.Errorf("complete(%q) = %q, %d, %v; want %q", test.line, got, pos, ok, test.want)
			}
			if out := take(m); test.list == "" && out != "" || test.list != "" && !strings.Contains(out, test.list) {
				t.Errorf("complete(%q) printed %q, want %q", test.line, out, test.list)
			}
		})
	}

	m := f.model("alice")
	c := completer{sh: m, ctx: context.Background()}
	if got, _, ok := c.complete("hel", 1, '\t'); ok {
		t.Errorf("a cursor in the middle of the line was completed: %q", got)
	}
}
