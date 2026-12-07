package shell

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestSplitCommandKeepsQuotedWords(t *testing.T) {
	args, err := splitCommand("place-item \"strange device\" \"a description\"")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"place-item", "strange device", "a description"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("splitCommand() = %#v, want %#v", args, want)
	}
}

func TestSplitCommandHonorsEscapesInsideQuotes(t *testing.T) {
	args, err := splitCommand(`say "a \"quoted\" word" 'it\'s'`)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"say", `a "quoted" word`, "it's"}; !reflect.DeepEqual(args, want) {
		t.Fatalf("splitCommand() = %#v, want %#v", args, want)
	}
}

func TestSplitCommandPreservesEmptyQuotedArguments(t *testing.T) {
	args, err := splitCommand("place-item \"\"")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(args, []string{"place-item", ""}) {
		t.Fatalf("splitCommand() = %#v, want an explicit empty argument", args)
	}
}

func TestSplitCommandRejectsUnterminatedQuotes(t *testing.T) {
	if _, err := splitCommand("say \"unfinished"); err == nil {
		t.Fatal("expected command execution to reject an unterminated quote")
	}
}

func TestCompletionUsesNestedRelativeAndAbsolutePaths(t *testing.T) {
	rooms := testDirectoryObject{children: map[string]filesystemObject{
		"workshop": testDirectoryObject{children: map[string]filesystemObject{
			"items": testDirectoryObject{children: map[string]filesystemObject{"strange-device": testLeafObject{}}},
		}},
		"warehouse": testLeafObject{},
	}}
	root := &pathNode{object: testDirectoryObject{children: map[string]filesystemObject{"rooms": rooms}}}
	model := &shell{location: root, fs: virtualFilesystem{root: root}, user: service.User{Role: service.RoleMember, Status: service.StatusActive}}

	relative := model.completionOptions(context.Background(), []string{"cd"}, "rooms/w")
	if got, want := candidateNames(relative), []string{"rooms/warehouse", "rooms/workshop/"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("nested relative candidates = %v, want %v", got, want)
	}

	absolute := model.completionOptions(context.Background(), []string{"cd"}, "/rooms/w")
	if got, want := candidateNames(absolute), []string{"/rooms/warehouse", "/rooms/workshop/"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("nested absolute candidates = %v, want %v", got, want)
	}

	current, err := model.fs.Resolve(context.Background(), root, "rooms")
	if err != nil {
		t.Fatal(err)
	}
	model.location = current
	local := model.completionOptions(context.Background(), []string{"cd"}, "w")
	if got, want := candidateNames(local), []string{"warehouse", "workshop/"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("current-directory candidates = %v, want %v", got, want)
	}
}

func TestPathCompletionOffersParentFromNonDirectoryLocation(t *testing.T) {
	root := &pathNode{object: testDirectoryObject{children: map[string]filesystemObject{
		"thread": testLeafObject{},
	}}}
	thread, err := (virtualFilesystem{root: root}).Resolve(context.Background(), root, "thread")
	if err != nil {
		t.Fatal(err)
	}
	model := &shell{location: thread, fs: virtualFilesystem{root: root}, user: service.User{Role: service.RoleMember, Status: service.StatusActive}}
	got := model.completionOptions(context.Background(), []string{"cd"}, "..")
	if values := candidateNames(got); !reflect.DeepEqual(values, []string{".."}) {
		t.Fatalf("parent completion from a resource = %v, want [..]", values)
	}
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
