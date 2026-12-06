package tui

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestCompletionContext(t *testing.T) {
	tests := []struct {
		line   string
		before []string
		prefix string
		start  int
	}{
		{line: "cd /boards/gen", before: []string{"cd"}, prefix: "/boards/gen", start: 3},
		{line: "board ", before: []string{"board"}, prefix: "", start: 6},
		{line: "user role ali", before: []string{"user", "role"}, prefix: "ali", start: 10},
	}
	for _, test := range tests {
		got, ok := completionContextAt(test.line, len([]rune(test.line)))
		if !ok || !reflect.DeepEqual(got.Before, test.before) || got.Prefix != test.prefix || got.TokenStart != test.start {
			t.Errorf("completionContextAt(%q) = (%v, %q, %d, %t)", test.line, got.Before, got.Prefix, got.TokenStart, ok)
		}
	}
}

func TestCompletionContextRequiresCursorAtEnd(t *testing.T) {
	if _, ok := completionContextAt("chat now", 4); ok {
		t.Fatal("expected completion to be disabled when the cursor is not at the end")
	}
}

func TestCommandTokenizationIsSharedWithCompletion(t *testing.T) {
	line := "place-item \"strange device\" \"a description\""
	args, err := splitCommand(line)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"place-item", "strange device", "a description"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("splitCommand() = %#v, want %#v", args, want)
	}

	incomplete := "place-item \"strange device "
	context, ok := completionContextAt(incomplete, len([]rune(incomplete)))
	if !ok || !reflect.DeepEqual(context.Before, []string{"place-item"}) || context.Prefix != "strange device " || !context.OpenQuote {
		t.Fatalf("unfinished quoted context was parsed incorrectly: %+v, ok=%t", context, ok)
	}

	closedLine := "place-item \"strange device\""
	closed, ok := completionContextAt(closedLine, len([]rune(closedLine)))
	if !ok || closed.Prefix != "strange device" || closed.OpenQuote {
		t.Fatalf("closed-quote context = %+v, ok=%t", closed, ok)
	}
}

func TestTokenizeCommandPreservesEmptyQuotedArguments(t *testing.T) {
	args, err := splitCommand("place-item \"\"")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(args, []string{"place-item", ""}) {
		t.Fatalf("splitCommand() = %#v, want an explicit empty argument", args)
	}
}

func TestTokenizeCommandRejectsUnterminatedQuotesDuringExecution(t *testing.T) {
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
	model := &sessionModel{location: root, filesystemRoot: root, user: service.User{Role: service.RoleMember, Status: service.StatusActive}}

	relative := model.completionOptions([]string{"cd"}, "rooms/w")
	if got, want := displayCompletionCandidates(relative), []string{"rooms/warehouse", "rooms/workshop/"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("nested relative candidates = %v, want %v", got, want)
	}

	absolute := model.completionOptions([]string{"cd"}, "/rooms/w")
	if got, want := displayCompletionCandidates(absolute), []string{"/rooms/warehouse", "/rooms/workshop/"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("nested absolute candidates = %v, want %v", got, want)
	}

	current, err := model.filesystem().Resolve(root, "rooms")
	if err != nil {
		t.Fatal(err)
	}
	model.location = current
	local := model.completionOptions([]string{"cd"}, "w")
	if got, want := displayCompletionCandidates(local), []string{"warehouse", "workshop/"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("current-directory candidates = %v, want %v", got, want)
	}
}

func TestPathCompletionOffersParentFromNonDirectoryLocation(t *testing.T) {
	root := &pathNode{object: testDirectoryObject{children: map[string]filesystemObject{
		"thread": testLeafObject{},
	}}}
	thread, err := (virtualFilesystem{root: root}).Resolve(root, "thread")
	if err != nil {
		t.Fatal(err)
	}
	model := &sessionModel{location: thread, filesystemRoot: root, user: service.User{Role: service.RoleMember, Status: service.StatusActive}}
	got := model.completionOptions([]string{"cd"}, "..")
	if values := displayCompletionCandidates(got); !reflect.DeepEqual(values, []string{".."}) {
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

func TestRenderingCompletionPreservesQuotesAndDirectories(t *testing.T) {
	directory, addSpace := renderCompletion(completionCandidate{Value: "rooms/workshop", IsDirectory: true}, 0, false)
	if directory != "rooms/workshop/" || addSpace {
		t.Fatalf("directory completion = %q, addSpace=%t", directory, addSpace)
	}
	quoted, addSpace := renderCompletion(completionCandidate{Value: "strange device"}, '"', true)
	if quoted != "\"strange device\"" || !addSpace {
		t.Fatalf("quoted completion = %q, addSpace=%t", quoted, addSpace)
	}
	quotedDirectory, addSpace := renderCompletion(completionCandidate{Value: "room name", IsDirectory: true}, '"', true)
	if quotedDirectory != "\"room name/" || addSpace {
		t.Fatalf("quoted directory completion = %q, addSpace=%t", quotedDirectory, addSpace)
	}
}

func TestMatchingCandidatesAndLongestCommonPrefix(t *testing.T) {
	got := displayCompletionCandidates(matchingCompletionCandidates([]completionCandidate{
		{Value: "restore"}, {Value: "reply"}, {Value: "recent"}, {Value: "reply"},
	}, "re"))
	want := []string{"recent", "reply", "restore"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("matchingCompletionCandidates() = %v, want %v", got, want)
	}
	if got := longestCommonPrefix([]string{"delete-thread", "delete-reply"}); got != "delete-" {
		t.Fatalf("longestCommonPrefix() = %q, want %q", got, "delete-")
	}
}

func TestHelpCompletesAvailableCommandNames(t *testing.T) {
	member := &sessionModel{user: service.User{Role: service.RoleMember}, location: rootNode()}
	got := displayCompletionCandidates(member.completionOptions([]string{"help"}, ""))
	for _, want := range []string{"help", "ls", "cd"} {
		if !contains(got, want) {
			t.Errorf("member help completion is missing %q: %v", want, got)
		}
	}
	if contains(got, "board") {
		t.Errorf("member help completion offers admin-only command: %v", got)
	}

	admin := &sessionModel{user: service.User{Role: service.RoleAdmin}, location: rootNode()}
	if got := displayCompletionCandidates(admin.completionOptions([]string{"help"}, "")); !contains(got, "board") {
		t.Errorf("admin help completion is missing admin-only command: %v", got)
	}

	for _, name := range displayCompletionCandidates(member.completionOptions([]string{"help"}, "c")) {
		if !strings.HasPrefix(name, "c") {
			t.Errorf("prefix %q completion returned %q", "c", name)
		}
	}
	if got := displayCompletionCandidates(member.completionOptions([]string{"help"}, "c")); len(got) == 0 {
		t.Error("prefix completion returned nothing")
	}

	if got, want := displayCompletionCandidates(member.completionOptions([]string{"?"}, "")), displayCompletionCandidates(member.completionOptions([]string{"help"}, "")); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("alias completion = %v, want %v", got, want)
	}
}

func TestHelpCompletesAllowedSubcommandNames(t *testing.T) {
	admin := &sessionModel{user: service.User{Role: service.RoleAdmin}, location: rootNode()}
	got := displayCompletionCandidates(admin.completionOptions([]string{"help", "board"}, ""))
	for _, want := range []string{"list", "create", "archive"} {
		if !contains(got, want) {
			t.Errorf("admin help board completion is missing %q: %v", want, got)
		}
	}
	if contains(got, "restore") {
		t.Errorf("help board completion offers a subcommand board does not define: %v", got)
	}
	if got, want := displayCompletionCandidates(admin.completionOptions([]string{"help", "board"}, "arc")), []string{"archive"}; !reflect.DeepEqual(got, want) {
		t.Errorf("prefix completion = %v, want %v", got, want)
	}
	if got := displayCompletionCandidates(admin.completionOptions([]string{"help", "ls"}, "")); len(got) != 0 {
		t.Errorf("command without subcommands completed %v", got)
	}
	if got := displayCompletionCandidates(admin.completionOptions([]string{"help", "not-a-command"}, "")); len(got) != 0 {
		t.Errorf("unknown command completed %v", got)
	}

	member := &sessionModel{user: service.User{Role: service.RoleMember}, location: rootNode()}
	if got := displayCompletionCandidates(member.completionOptions([]string{"help", "board"}, "")); len(got) != 0 {
		t.Errorf("member completed admin-only subcommands %v", got)
	}
}

func TestCompleterOffersWhatToTypeNext(t *testing.T) {
	f := newTestForum(t, "alice", "alicia")
	check(t, f.store.CreateBoard(context.Background(), "general", "General", ""))
	c := completer{f.model("alice")}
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
