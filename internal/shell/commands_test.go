package shell

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestCommandRegistryMetadata(t *testing.T) {
	locations := []*pathNode{
		rootNode(),
		boardNode(service.Board{ID: 1, Slug: "general"}),
		threadNode(service.Board{ID: 1, Slug: "general"}, 12),
	}
	for _, loc := range locations {
		model := &shell{user: service.User{Role: service.RoleAdmin}, location: loc}
		seen := make(map[string]bool)
		for _, cmd := range model.contextCommands() {
			if cmd.Name == "" || cmd.Description == "" || cmd.Group == "" {
				t.Errorf("command metadata is incomplete: %+v", cmd)
			}
			if seen[strings.ToLower(cmd.Name)] {
				t.Errorf("duplicate command name %q at %s", cmd.Name, loc.Path())
			}
			seen[strings.ToLower(cmd.Name)] = true
			if len(cmd.Subcommands) == 0 && cmd.Handler == nil {
				t.Errorf("command %q has no handler", cmd.Name)
			}
			for _, alias := range cmd.Aliases {
				if seen[strings.ToLower(alias)] {
					t.Errorf("duplicate command alias %q", alias)
				}
				seen[strings.ToLower(alias)] = true
			}
			for _, subcommand := range cmd.Subcommands {
				if subcommand.Name == "" || subcommand.Description == "" || subcommand.Handler == nil {
					t.Errorf("subcommand metadata is incomplete under %q: %+v", cmd.Name, subcommand)
				}
			}
		}
	}
}

func TestCommandAvailabilityFollowsLocation(t *testing.T) {
	member := &shell{user: service.User{Role: service.RoleMember}, location: rootNode()}
	rootCommands := commandNamesForContext(member)
	rootNames := strings.Join(rootCommands, " ")
	for _, unavailable := range []string{"threads", "new", "reply", "delete-reply"} {
		if contains(rootCommands, unavailable) {
			t.Fatalf("root command list includes location-specific command %q: %s", unavailable, rootNames)
		}
	}
	if contains(rootCommands, "board") || contains(rootCommands, "invite") {
		t.Fatalf("member command list includes privileged commands: %s", rootNames)
	}
	if !contains(rootCommands, "show") || !contains(rootCommands, "delete-thread") || !contains(rootCommands, "recent") {
		t.Fatalf("root command list is missing global navigation, recent activity, or ID-based deletion: %s", rootNames)
	}

	member.location = boardNode(service.Board{ID: 1, Slug: "general"})
	boardCommandsForUser := commandNamesForContext(member)
	boardNames := strings.Join(boardCommandsForUser, " ")
	for _, available := range []string{"new"} {
		if !contains(boardCommandsForUser, available) {
			t.Fatalf("board command list is missing %q: %s", available, boardNames)
		}
	}
	if contains(boardCommandsForUser, "threads") || contains(boardCommandsForUser, "reply") || contains(boardCommandsForUser, "delete-reply") {
		t.Fatalf("board command list includes thread-only commands: %s", boardNames)
	}

	member.location = threadNode(service.Board{ID: 1, Slug: "general"}, 12)
	threadCommandsForUser := commandNamesForContext(member)
	threadNames := strings.Join(threadCommandsForUser, " ")
	for _, available := range []string{"reply", "delete-thread", "delete-reply"} {
		if !contains(threadCommandsForUser, available) {
			t.Fatalf("thread command list is missing %q: %s", available, threadNames)
		}
	}
	if contains(threadCommandsForUser, "new") || contains(threadCommandsForUser, "threads") {
		t.Fatalf("thread command list includes board-only commands: %s", threadNames)
	}
}

func TestContextualDeleteThreadShadowsGlobalCommand(t *testing.T) {
	member := &shell{user: service.User{Role: service.RoleMember}, location: rootNode()}
	rootCommand, ok := member.lookupAvailableCommand("delete-thread")
	if !ok || rootCommand.validateArgs([]string{"12"}) != nil || rootCommand.validateArgs(nil) == nil {
		t.Fatalf("global delete-thread should require exactly one explicit ID: %+v, %t", rootCommand, ok)
	}

	member.location = threadNode(service.Board{ID: 1, Slug: "general"}, 12)
	threadCommand, ok := member.lookupAvailableCommand("delete-thread")
	if !ok || threadCommand.validateArgs(nil) != nil || threadCommand.validateArgs([]string{"12"}) != nil || threadCommand.validateArgs([]string{"12", "13"}) == nil {
		t.Fatalf("thread-local delete-thread should accept zero or one ID: %+v, %t", threadCommand, ok)
	}
	if threadCommand.Arguments[0].Completer == nil {
		t.Fatal("thread-local delete-thread should offer thread ID completion")
	}
}

func TestHelpUsesCommandsAvailableAtCurrentLocation(t *testing.T) {
	f := newTestForum(t, "alice")
	member := f.model("alice")
	rootHelp := run(member, "help")
	if !strings.Contains(rootHelp, "cd [path]") || !helpHasCommand(rootHelp, "show") {
		t.Fatalf("root help is missing global commands:\n%s", rootHelp)
	}
	for _, unavailable := range []string{"threads", "new", "reply", "delete-reply"} {
		if helpHasCommand(rootHelp, unavailable) {
			t.Fatalf("root help exposes location-specific command %q:\n%s", unavailable, rootHelp)
		}
	}

	member.location = boardNode(service.Board{ID: 1, Slug: "general"})
	boardHelp := run(member, "help")
	if !helpHasCommand(boardHelp, "new") || helpHasCommand(boardHelp, "threads") || helpHasCommand(boardHelp, "reply") {
		t.Fatalf("board help has incorrect commands:\n%s", boardHelp)
	}

	member.location = threadNode(service.Board{ID: 1, Slug: "general"}, 12)
	threadHelp := run(member, "help")
	if !strings.Contains(threadHelp, "reply") || !strings.Contains(threadHelp, "delete-reply") || !strings.Contains(threadHelp, "delete-thread") {
		t.Fatalf("thread help is missing thread commands:\n%s", threadHelp)
	}
	if helpHasCommand(threadHelp, "new") || helpHasCommand(threadHelp, "threads") {
		t.Fatalf("thread help exposes board-only commands:\n%s", threadHelp)
	}

	adminHelp := run(f.model("admin"), "help board archive")
	if !strings.Contains(adminHelp, "Usage: board archive <slug>") || !strings.Contains(adminHelp, "Administrators only.") {
		t.Fatalf("subcommand help is missing registry metadata:\n%s", adminHelp)
	}
}

func TestHelpListsContextSpecificGroupsBeforeGlobalGroups(t *testing.T) {
	f := newTestForum(t, "alice")
	root := rootNode()
	room := &pathNode{name: "chat", object: roomObject{id: 1}, parent: root}

	board := boardNode(service.Board{ID: 1, Slug: "general"})
	thread := threadNode(service.Board{ID: 1, Slug: "general"}, 12)

	for _, test := range []struct {
		name     string
		location *pathNode
		role     string
		want     []string
	}{
		{name: "room location", location: room, role: service.RoleMember, want: []string{"Room", "General", "Navigation", "Messages", "Posting", "Permissions"}},
		{name: "board location", location: board, role: service.RoleMember, want: []string{"Board", "General", "Navigation", "Messages", "Posting", "Permissions"}},
		{name: "thread location shadows global posting command", location: thread, role: service.RoleMember, want: []string{"Thread", "General", "Navigation", "Messages", "Permissions"}},
		{name: "administrator at root", location: root, role: service.RoleAdmin, want: []string{"General", "Navigation", "Messages", "Posting", "Permissions", "Administration"}},
		{name: "administrator in a room", location: room, role: service.RoleAdmin, want: []string{"Room", "General", "Navigation", "Messages", "Posting", "Permissions", "Administration"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			username := "alice"
			if test.role == service.RoleAdmin {
				username = "admin"
			}
			model := f.model(username)
			model.location = test.location
			help := run(model, "help")
			got := helpGroupNames(strings.Split(help, "\n"))
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("help groups = %v, want %v; output:\n%s", got, test.want, help)
			}
		})
	}
}

func helpGroupNames(lines []string) []string {
	var groups []string
	for _, line := range lines {
		if strings.HasSuffix(line, ":") && strings.TrimSpace(line) == line {
			groups = append(groups, strings.TrimSuffix(line, ":"))
		}
	}
	return groups
}

func helpHasCommand(help, name string) bool {
	for _, line := range strings.Split(help, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == name {
			return true
		}
	}
	return false
}

func TestExecuteUsesAvailableHandlersAndPermissions(t *testing.T) {
	member := newTestForum(t, "alice").model("alice")
	run(member, "cd /boards")
	member.execute(context.Background(), "pwd")
	if got := take(member); member.done || got != "/boards" {
		t.Fatalf("pwd dispatch failed: done=%t output=%q", member.done, got)
	}

	member.execute(context.Background(), "board archive general")
	if got := take(member); member.done || !strings.Contains(got, service.ErrPermissionDenied.Error()) {
		t.Fatalf("administrator command was not denied: done=%t output=%q", member.done, got)
	}

	member.execute(context.Background(), "quit")
	if !member.done {
		t.Fatal("quit alias did not invoke the exit handler")
	}
}

func TestExecuteDeniesUnauthorizedSubcommandsWithoutLeakingThem(t *testing.T) {
	member := newTestForum(t, "alice").model("alice")

	// A valid subcommand and a bogus one must look the same to someone who
	// cannot use the parent command. Both must report permission denied, so
	// that such a member cannot list the real subcommands by guessing.
	want := "Error: " + service.ErrPermissionDenied.Error()
	for _, line := range []string{"board archive general", "board frobnicate", "board"} {
		got := run(member, line)
		if got != want {
			t.Fatalf("%q = %q, want only %q", line, got, want)
		}
		if strings.Contains(got, "subcommand") {
			t.Fatalf("%q leaked subcommand information: %q", line, got)
		}
	}
}

func TestFilesystemCommandsSeparateListingFromDisplay(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	_, threadID := addBoard(t, f, 1, 1)
	thread := strconv.Itoa(threadID)
	member := f.model("bob")

	if got := run(member, "show"); got != "Nothing to show at /." {
		t.Fatalf("show at root = %q, want a clear no-content message", got)
	}
	if got, want := run(member, "show /boards general"), "Error: too many arguments\nUsage: show [path]"; got != want {
		t.Fatalf("show with multiple arguments = %q, want %q", got, want)
	}
	if got := run(member, "ls"); got != "boards/\nusers/\nchat\nself/" {
		t.Fatalf("ls at root = %q, want immediate boards/, users/, chat, and self/ entries", got)
	}

	if got := run(member, "cd /boards"); got != "" || member.location.Path() != "/boards" {
		t.Fatalf("cd should only change location: output=%q path=%q", got, member.location.Path())
	}
	if got := run(member, "ls"); got != "general/" {
		t.Fatalf("ls /boards = %q, want general/", got)
	}
	boardsContent := run(member, "show")
	for _, want := range []string{"SLUG", "general", "General Discussion", "active", "A place for general threads."} {
		if !strings.Contains(boardsContent, want) {
			t.Errorf("show at /boards is missing %q:\n%s", want, boardsContent)
		}
	}

	if got := run(member, "cd general"); got != "" || member.location.Path() != "/boards/general" {
		t.Fatalf("cd into board should not display it: output=%q path=%q", got, member.location.Path())
	}
	boardContent := run(member, "show")
	for _, want := range []string{"General Discussion: A place for general threads.", "ID  THREAD", thread, "Thread 001"} {
		if !strings.Contains(boardContent, want) {
			t.Errorf("show on a board is missing %q:\n%s", want, boardContent)
		}
	}
	if got := run(member, "ls"); got != thread {
		t.Fatalf("ls in board = %q, want thread entry %s", got, thread)
	}

	if got := run(member, "cd "+thread); got != "" || member.location.Path() != "/boards/general/"+thread {
		t.Fatalf("cd into thread should only change location: output=%q path=%q", got, member.location.Path())
	}
	boardsContent = run(member, "show /boards/")
	if !strings.Contains(boardsContent, "SLUG") || !strings.Contains(boardsContent, "general") {
		t.Fatalf("show /boards/ from a thread should display the board listing:\n%s", boardsContent)
	}
	threadContent := run(member, "show")
	for _, want := range []string{"Thread 001", "Opening post", "Reply 001"} {
		if !strings.Contains(threadContent, want) {
			t.Errorf("show on a thread is missing %q:\n%s", want, threadContent)
		}
	}
}

func TestMemberCanListAndShowUserProfiles(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	member := f.model("bob")

	if got, want := run(member, "ls /users"), "admin/\nalice/\nbob/"; got != want {
		t.Fatalf("member ls /users = %q, want %q", got, want)
	}
	got := run(member, "show /users/alice")
	for _, want := range []string{"Username: alice", "Role: member", "Joined:"} {
		if !strings.Contains(got, want) {
			t.Errorf("member show /users/alice is missing %q:\n%s", want, got)
		}
	}
}

func TestCompletionUsesAvailableCommands(t *testing.T) {
	member := &shell{user: service.User{Role: service.RoleMember}, location: rootNode()}
	rootCommands := candidateNames(member.completionOptions(context.Background(), nil, ""))
	if !contains(rootCommands, "pwd") || !contains(rootCommands, "recent") || contains(rootCommands, "new") || contains(rootCommands, "reply") {
		t.Fatalf("root completion has incorrect commands: %v", rootCommands)
	}

	member.location = boardNode(service.Board{ID: 1, Slug: "general"})
	boardCommandsForUser := candidateNames(member.completionOptions(context.Background(), nil, ""))
	if !contains(boardCommandsForUser, "new") || contains(boardCommandsForUser, "threads") || contains(boardCommandsForUser, "reply") {
		t.Fatalf("board completion has incorrect commands: %v", boardCommandsForUser)
	}

	member.location = threadNode(service.Board{ID: 1, Slug: "general"}, 12)
	threadCommandsForUser := candidateNames(member.completionOptions(context.Background(), nil, ""))
	if !contains(threadCommandsForUser, "reply") || !contains(threadCommandsForUser, "delete-reply") || contains(threadCommandsForUser, "new") {
		t.Fatalf("thread completion has incorrect commands: %v", threadCommandsForUser)
	}

	admin := &shell{user: service.User{Role: service.RoleAdmin}, location: rootNode()}
	adminCommands := candidateNames(admin.completionOptions(context.Background(), nil, ""))
	if !contains(adminCommands, "board") || !contains(adminCommands, "invite") {
		t.Fatalf("admin completion is missing privileged commands: %v", adminCommands)
	}
	subcommands := candidateNames(admin.completionOptions(context.Background(), []string{"board"}, ""))
	if !contains(subcommands, "create") || !contains(subcommands, "archive") || contains(subcommands, "restore") {
		t.Fatalf("admin completion has incorrect board subcommands: %v", subcommands)
	}
}

func TestFilesystemPathTreeBuildsCanonicalPaths(t *testing.T) {
	root := rootNode()
	boards := boardsListNode()
	board := boardNode(service.Board{ID: 4, Slug: "general"})
	thread := threadNode(service.Board{ID: 4, Slug: "general"}, 12)

	if root.Path() != "/" || boards.Path() != "/boards" || board.Path() != "/boards/general" {
		t.Fatalf("unexpected paths: root=%q boards=%q board=%q", root.Path(), boards.Path(), board.Path())
	}
	if thread.Path() != "/boards/general/12" {
		t.Fatalf("unexpected canonical thread path: %q", thread.Path())
	}
	if thread.Parent().Path() != board.Path() {
		t.Fatal("thread parent was not preserved")
	}
	if board.Parent().Path() != "/boards" || boards.Parent().Path() != "/" {
		t.Fatal("path-node ancestry was not preserved")
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func rootNode() *pathNode {
	return &pathNode{object: rootDirectory{}}
}

func boardsListNode() *pathNode {
	root := rootNode()
	return &pathNode{name: "boards", object: boardsDirectory{}, parent: root}
}

func boardNode(board service.Board) *pathNode {
	boards := boardsListNode()
	return &pathNode{name: board.Slug, object: boardObject{id: board.ID}, parent: boards}
}

func threadNode(board service.Board, id int) *pathNode {
	boardPath := boardNode(board)
	return &pathNode{name: strconv.Itoa(id), object: threadObject{id: id}, parent: boardPath}
}

func TestChangeDirectoryWithoutArgumentReturnsToRoot(t *testing.T) {
	start := boardsListNode() // a node at /boards whose parent is root
	m := &shell{
		user:     service.User{Role: service.RoleMember, Status: service.StatusActive},
		location: start,
		fs:       virtualFilesystem{root: start.parent},
	}
	m.changeDirectory(context.Background(), nil)
	if got := m.location.Path(); got != "/" {
		t.Fatalf("cd with no argument went to %q, want /", got)
	}
}

func TestWhoamiShowsNameAndRole(t *testing.T) {
	f := newTestForum(t, "bob")
	if got := run(f.model("bob"), "whoami"); got != "bob (member)" {
		t.Errorf("whoami = %q, want %q", got, "bob (member)")
	}
	if got := run(f.model("admin"), "whoami"); got != "admin (admin)" {
		t.Errorf("whoami = %q, want %q", got, "admin (admin)")
	}
}

func TestHelpLinesUpEveryDescription(t *testing.T) {
	help := run(newTestForum(t).model("admin"), "help")
	column := -1
	for _, line := range strings.Split(help, "\n") {
		if !strings.HasPrefix(line, "  ") {
			continue // a group heading, a blank line or the closing hint
		}
		gap := strings.Index(line[2:], "  ")
		if gap < 0 {
			t.Fatalf("no gap between usage and description: %q", line)
		}
		start := 2 + gap + len(line[2+gap:]) - len(strings.TrimLeft(line[2+gap:], " "))
		if column == -1 {
			column = start
		}
		if start != column {
			t.Errorf("description starts at column %d, want %d: %q", start, column, line)
		}
	}
	if !strings.Contains(help, "  board create <slug> <name> [description...]  ") {
		t.Errorf("a long usage is not followed by two spaces:\n%s", help)
	}
}

func TestInviteListShowsExpiryOnlyForUsableInvites(t *testing.T) {
	admin := newTestForum(t, "alice").model("admin")
	if got := run(admin, "invite create"); !strings.Contains(got, "Invitation created: ") {
		t.Fatalf("invite create printed %q", got)
	}
	var available, redeemed string
	for _, line := range strings.Split(run(admin, "invite list"), "\n") {
		switch {
		case strings.Contains(line, "available"):
			available = line
		case strings.Contains(line, "redeemed by alice"):
			redeemed = line
		}
	}
	// An expiry ends in a time of day, such as 14:05.
	if !strings.Contains(available, ":") {
		t.Errorf("an available invitation shows no expiry: %q", available)
	}
	if redeemed == "" || strings.Contains(redeemed, ":") {
		t.Errorf("a redeemed invitation is missing or shows an expiry: %q", redeemed)
	}
}

func TestRecentNamesTheBoardOfEachThread(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	addBoard(t, f, 1, 0)
	lines := strings.Split(run(f.model("bob"), "recent"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[1], "ID  BOARD") || !strings.HasPrefix(lines[2], "1   general  Thread 001") {
		t.Errorf("recent printed:\n%s", strings.Join(lines, "\n"))
	}
}

func TestAdminMessagesNameTheMember(t *testing.T) {
	f := newTestForum(t, "bob")
	admin := f.model("admin")
	if got := run(admin, "user suspend bob"); got != "bob is suspended." {
		t.Errorf("user suspend = %q", got)
	}
	if got := run(admin, "user activate bob"); got != "bob is active again." {
		t.Errorf("user activate = %q", got)
	}
}

func TestDeleteReplyRejectsANonNumber(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	_, threadID := addBoard(t, f, 1, 0)
	m := f.model("alice")
	run(m, fmt.Sprintf("cd /boards/general/%d", threadID))
	if got, want := run(m, "delete-reply x"), `Error: invalid reply number "x"`; got != want {
		t.Errorf("delete-reply x = %q, want %q", got, want)
	}
}

func TestNewAsksAgainForATitleThatIsTooLong(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	addBoard(t, f, 0, 0)
	m := f.model("alice")
	run(m, "cd /boards/general")
	long := strings.Repeat("x", service.MaxTitleLength+1)
	got := runTyping(m, "new", long, "Short title", "Body", ".")
	if !strings.Contains(got, service.ErrTitleTooLong.Error()) || !strings.Contains(got, "Thread created") {
		t.Errorf("new with a long title printed:\n%s", got)
	}
}
