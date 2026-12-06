package tui

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestFilesystemResolveBuildsPathsOutsideObjects(t *testing.T) {
	root := &pathNode{object: rootDirectory{}}
	fs := virtualFilesystem{root: root}

	boards, err := fs.Resolve(root, "/boards")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := boards.object.(boardsDirectory); !ok {
		t.Fatalf("Resolve(/boards) returned %T, want boardsDirectory", boards.object)
	}
	if boards.Path() != "/boards" || boards.Parent() != root {
		t.Fatalf("boards path node has unexpected path or parent: path=%q parent=%p", boards.Path(), boards.Parent())
	}

	board := boardObject{id: 7}
	boardPath := &pathNode{name: "general", object: board, parent: boards}
	topic := topicObject{id: 42}
	topicPath := &pathNode{name: "42", object: topic, parent: boardPath}

	if boardPath.Path() != "/boards/general" || topicPath.Path() != "/boards/general/42" {
		t.Fatalf("unexpected paths: board=%q topic=%q", boardPath.Path(), topicPath.Path())
	}
	if topicPath.Parent() != boardPath || boardPath.Parent() != boards {
		t.Fatal("path tree did not preserve parent links")
	}

	// The resource values hold only identity, not path or parent state.
	if board.id != 7 {
		t.Fatalf("board object changed unexpectedly: %d", board.id)
	}
	if topic.id != 42 {
		t.Fatalf("topic object changed unexpectedly: %d", topic.id)
	}
}

func TestFilesystemResolveDoesNotTraverseThroughTopic(t *testing.T) {
	fs := virtualFilesystem{}
	root := fs.Root()
	boards := &pathNode{name: "boards", object: boardsDirectory{}, parent: root}
	board := &pathNode{
		name: "general", object: boardObject{id: 7},
		parent: boards,
	}
	topic := &pathNode{name: "42", object: topicObject{id: 42}, parent: board}

	if _, err := fs.Resolve(topic, "replies"); err == nil {
		t.Fatal("expected a topic object to reject child traversal")
	}
}

func TestFilesystemResolveNormalizesParentTraversalByWalkingPathTree(t *testing.T) {
	fs := virtualFilesystem{}
	root := fs.Root()

	got, err := fs.Resolve(root, "boards/..")
	if err != nil {
		t.Fatal(err)
	}
	if got.Path() != "/" {
		t.Fatalf("Resolve(boards/..) = %s, want /", got.Path())
	}

	boards := &pathNode{name: "boards", object: boardsDirectory{}, parent: root}
	board := &pathNode{
		name: "general", object: boardObject{id: 7},
		parent: boards,
	}
	topic := &pathNode{name: "42", object: topicObject{id: 42}, parent: board}

	got, err = fs.Resolve(topic, "../..")
	if err != nil {
		t.Fatal(err)
	}
	if got.Path() != "/boards" {
		t.Fatalf("Resolve(../..) = %s, want /boards", got.Path())
	}

	got, err = fs.Resolve(topic, "../../..")
	if err != nil {
		t.Fatal(err)
	}
	if got.Path() != "/" {
		t.Fatalf("Resolve(../../..) = %s, want /", got.Path())
	}
}

func TestFilesystemTraversalUsesDirectoryInterface(t *testing.T) {
	fs := virtualFilesystem{}
	root := fs.Root()

	customObject := testDirectoryObject{}
	nestedObject := testDirectoryObject{}
	leafObject := testLeafObject{}
	nestedObject.children = map[string]filesystemObject{"leaf": leafObject}
	customObject.children = map[string]filesystemObject{"nested": nestedObject}

	custom := &pathNode{name: "custom", object: customObject, parent: root}
	got, err := fs.Resolve(custom, "nested/leaf")
	if err != nil {
		t.Fatal(err)
	}
	if got.Path() != "/custom/nested/leaf" {
		t.Fatalf("Resolve returned %s, want /custom/nested/leaf", got.Path())
	}

	entries, err := fs.Children(custom)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].name != "nested" {
		t.Fatalf("Children(custom) = %#v, want nested entry", entries)
	}

	parent, err := fs.Resolve(got, "..")
	if err != nil {
		t.Fatal(err)
	}
	if parent.Path() != "/custom/nested" {
		t.Fatalf("parent of %s = %s, want /custom/nested", got.Path(), parent.Path())
	}
}

func TestBoardsDirectoryReadsCurrentBoardsOnEveryListing(t *testing.T) {
	boards := &testBoardService{
		boards: []service.BoardListing{{
			ID: 1, Slug: "general", Name: "General", Description: "General discussion", Status: service.BoardActive,
		}},
	}
	model := &sessionModel{boards: boards}
	fs := virtualFilesystem{model: model}
	root := fs.Root()
	boardsPath := &pathNode{name: "boards", object: boardsDirectory{}, parent: root}

	first, err := fs.Children(boardsPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || first[0].Path() != "/boards/general" {
		t.Fatalf("first listing = %#v, want /boards/general", first)
	}

	boards.boards = append(boards.boards, service.BoardListing{
		ID: 2, Slug: "development", Name: "Development", Status: service.BoardActive,
	})
	second, err := fs.Children(boardsPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 2 || second[1].Path() != "/boards/development" {
		t.Fatalf("second listing did not reflect the added board: %#v", second)
	}
}

func TestFilesystemDoesNotExposeRecentAsAnAlternateTopicPath(t *testing.T) {
	if _, err := (virtualFilesystem{}).Resolve(nil, "/recent/42"); err == nil {
		t.Fatal("expected /recent to be absent from the filesystem tree")
	}
}

func TestRoomDisplayReloadsCurrentRoomState(t *testing.T) {
	world := &testWorldAccess{room: service.WorldRoom{
		ID: 1, OwnerID: 2, Owner: "alice",
		Description: "The current description.",
	}}
	model := &sessionModel{ctx: context.Background(), world: world}
	fs := virtualFilesystem{model: model}

	// The object holds only identity, so Display has nothing to render but the
	// state it loads from the service.
	content, err := roomObject{id: 1}.Display(fs)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "The current description.") {
		t.Fatalf("room display did not reflect the service's current description: %s", content)
	}
}

type testWorldAccess struct {
	service.WorldAccess
	room     service.WorldRoom
	userRoom service.WorldRoom
	// itemErr, when set, is what GetItemBySlug fails with instead of "not found".
	itemErr error
}

// GetItemBySlug knows one item, "lamp".
func (w *testWorldAccess) GetItemBySlug(_ context.Context, roomID int, slug string) (service.WorldItem, error) {
	if w.itemErr != nil {
		return service.WorldItem{}, w.itemErr
	}
	if slug == "lamp" {
		return service.WorldItem{RoomID: roomID, Slug: "lamp", Name: "Lamp"}, nil
	}
	return service.WorldItem{}, service.ErrItemNotFound
}

func (w *testWorldAccess) Room(context.Context, int) (service.WorldRoom, error) {
	return w.room, nil
}

func (w *testWorldAccess) UserRoom(context.Context, string) (service.WorldRoom, error) {
	return w.userRoom, nil
}

func (w *testWorldAccess) ListItems(context.Context, int) ([]service.WorldItem, error) {
	return nil, nil
}

func (w *testWorldAccess) Occupants(context.Context, int) ([]service.WorldOccupant, error) {
	return nil, nil
}

type testDirectoryObject struct {
	children map[string]filesystemObject
}

func (testDirectoryObject) Commands() []command { return nil }

func (l testDirectoryObject) Lookup(_ virtualFilesystem, name string) (filesystemObject, error) {
	child, ok := l.children[name]
	if !ok {
		return nil, fmt.Errorf("no such test child: %s", name)
	}
	return child, nil
}

func (l testDirectoryObject) ReadDir(_ virtualFilesystem) ([]filesystemEntry, error) {
	entries := make([]filesystemEntry, 0, len(l.children))
	for name, child := range l.children {
		entries = append(entries, filesystemEntry{name: name, object: child})
	}
	return entries, nil
}

type testLeafObject struct{}

func (testLeafObject) Commands() []command { return nil }

type testBoardService struct {
	service.BoardService
	boards        []service.BoardListing
	threads       map[int][]service.ThreadListing
	boardDetails  map[string]service.Board
	threadDetails map[int]service.Thread
	comments      map[int][]service.Comment
}

func (s *testBoardService) ListBoards(context.Context) ([]service.BoardListing, error) {
	return append([]service.BoardListing(nil), s.boards...), nil
}

func (s *testBoardService) GetBoardBySlug(_ context.Context, slug string) (service.Board, error) {
	if board, ok := s.boardDetails[slug]; ok {
		return board, nil
	}
	for _, board := range s.boards {
		if board.Slug == slug {
			return service.Board{
				ID: board.ID, Slug: board.Slug, Name: board.Name,
				Description: board.Description, Status: board.Status,
			}, nil
		}
	}
	return service.Board{}, service.ErrBoardNotFound
}

func (s *testBoardService) GetBoardByID(_ context.Context, id int) (service.Board, error) {
	for _, board := range s.boardDetails {
		if board.ID == id {
			return board, nil
		}
	}
	for _, board := range s.boards {
		if board.ID == id {
			return service.Board{
				ID: board.ID, Slug: board.Slug, Name: board.Name,
				Description: board.Description, Status: board.Status,
			}, nil
		}
	}
	return service.Board{}, service.ErrBoardNotFound
}

func (s *testBoardService) ListThreadsPage(_ context.Context, boardID, page, pageSize int) ([]service.ThreadListing, int, error) {
	threads := s.threads[boardID]
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	start := (page - 1) * pageSize
	if start >= len(threads) {
		return nil, len(threads), nil
	}
	end := start + pageSize
	if end > len(threads) {
		end = len(threads)
	}
	return append([]service.ThreadListing(nil), threads[start:end]...), len(threads), nil
}

func (s *testBoardService) GetThreadByID(_ context.Context, id int) (service.Thread, error) {
	thread, ok := s.threadDetails[id]
	if !ok {
		return service.Thread{}, service.ErrThreadNotFound
	}
	return thread, nil
}

func (s *testBoardService) ListCommentsPage(_ context.Context, threadID, page, pageSize int) ([]service.Comment, int, error) {
	comments := s.comments[threadID]
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 10
	}
	start := (page - 1) * pageSize
	if start >= len(comments) {
		return nil, len(comments), nil
	}
	end := start + pageSize
	if end > len(comments) {
		end = len(comments)
	}
	return append([]service.Comment(nil), comments[start:end]...), len(comments), nil
}

func TestBoardReadDirReturnsEveryTopicAcrossPages(t *testing.T) {
	threads := make([]service.ThreadListing, 105)
	for i := range threads {
		threads[i] = service.ThreadListing{ID: i + 1}
	}
	boardService := &testBoardService{
		threads: map[int][]service.ThreadListing{7: threads},
	}
	fs := virtualFilesystem{model: &sessionModel{boards: boardService}}

	entries, err := (boardObject{id: 7}).ReadDir(fs)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(threads) {
		t.Fatalf("ReadDir returned %d topics, want %d", len(entries), len(threads))
	}
	if entries[0].name != "1" || entries[len(entries)-1].name != strconv.Itoa(len(threads)) {
		t.Fatalf("ReadDir returned unexpected topic names: first=%q last=%q", entries[0].name, entries[len(entries)-1].name)
	}
}

func TestBoardsDirectoryDisplaysPreviousBoardTable(t *testing.T) {
	boardService := &testBoardService{
		boards: []service.BoardListing{
			{ID: 7, Slug: "general", Name: "General Discussion", Description: "A place for general topics.", Status: service.BoardActive},
			{ID: 8, Slug: "development", Name: "Development", Status: service.BoardArchived},
		},
	}
	fs := virtualFilesystem{model: &sessionModel{boards: boardService}}
	content, err := (boardsDirectory{}).Display(fs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"SLUG                 BOARD                         STATUS",
		"general", "General Discussion", "active",
		"A place for general topics.", "development", "Development", "archived",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("boards directory display is missing %q:\n%s", want, content)
		}
	}
}

func TestBoardAndTopicDisplayTheirOwnContent(t *testing.T) {
	threads := make([]service.ThreadListing, 105)
	for i := range threads {
		threads[i] = service.ThreadListing{
			ID: i + 1, Title: fmt.Sprintf("Topic %03d", i+1), ReplyCount: i,
		}
	}
	board := boardObject{id: 7}
	thread := service.Thread{
		ID: 42, BoardID: 7, Title: "A topic",
		Author: service.User{Username: "alice"}, Body: "Opening post",
	}
	comments := make([]service.Comment, 105)
	for i := range comments {
		comments[i] = service.Comment{
			ID: i + 1, ThreadID: 42, Body: fmt.Sprintf("Reply %03d", i+1),
			Author: service.User{Username: "bob"},
		}
	}
	boardService := &testBoardService{
		boardDetails: map[string]service.Board{"general": {
			ID: 7, Slug: "general", Name: "General Discussion",
			Description: "A place for general topics.", Status: service.BoardActive,
		}},
		threads:       map[int][]service.ThreadListing{7: threads},
		threadDetails: map[int]service.Thread{42: thread},
		comments:      map[int][]service.Comment{42: comments},
	}
	fs := virtualFilesystem{model: &sessionModel{boards: boardService}}
	boardContent, err := board.Display(fs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"General Discussion — A place for general topics.",
		"Board status: active", "ID    TOPIC", "Topic 001", "Topic 105",
	} {
		if !strings.Contains(boardContent, want) {
			t.Errorf("board content does not contain %q:\n%s", want, boardContent)
		}
	}

	topicContent, err := (topicObject{id: 42}).Display(fs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[42] A topic", "alice:", "Opening post", "105 replies", "Reply 001", "Reply 105"} {
		if !strings.Contains(topicContent, want) {
			t.Errorf("topic content does not contain %q", want)
		}
	}
}

func TestPathNodeUsesStandardPathJoining(t *testing.T) {
	root := &pathNode{object: rootDirectory{}}
	child := &pathNode{name: "boards", object: boardsDirectory{}, parent: root}
	if got, want := path.Join(child.Parent().Path(), child.name), "/boards"; got != want {
		t.Fatalf("joined path = %q, want %q", got, want)
	}
}

type testUserSession struct {
	service.UserSession
	actor    service.User
	profiles []service.UserProfile
}

func (s *testUserSession) GetUserByID(_ context.Context, id int) (service.User, error) {
	if s.actor.ID == id {
		return s.actor, nil
	}
	return service.User{}, service.ErrUserNotFound
}

func (s *testUserSession) GetUserProfileByUsername(_ context.Context, username string) (service.UserProfile, error) {
	for _, profile := range s.profiles {
		if profile.Username == username {
			return profile, nil
		}
	}
	return service.UserProfile{}, service.ErrUserNotFound
}

func (s *testUserSession) ListUserProfiles(context.Context) ([]service.UserProfile, error) {
	return append([]service.UserProfile(nil), s.profiles...), nil
}

func TestUsersDirectoryUsesPublicProfiles(t *testing.T) {
	joinedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	profile := service.UserProfile{
		Username: "alice", DisplayName: "Alice Example",
		Role: service.RoleAdmin, JoinedAt: joinedAt,
		LastSeenAt: time.Date(2026, time.November, 28, 12, 34, 56, 0, time.UTC),
	}
	users := &testUserSession{profiles: []service.UserProfile{profile}}
	fs := virtualFilesystem{model: &sessionModel{users: users}}

	entries, err := (usersDirectory{}).ReadDir(fs)
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	if len(entries) != 1 || entries[0].name != "alice" {
		t.Fatalf("ReadDir() = %#v, want one alice entry", entries)
	}
	object, ok := entries[0].object.(userObject)
	if !ok || object.username != profile.Username {
		t.Fatalf("directory entry object = %#v, want a userObject for %q", entries[0].object, profile.Username)
	}

	lookedUp, err := (usersDirectory{}).Lookup(fs, "alice")
	if err != nil {
		t.Fatalf("Lookup() error = %v", err)
	}
	lookupObject, ok := lookedUp.(userObject)
	if !ok || lookupObject.username != profile.Username {
		t.Fatalf("Lookup() = %#v, want a userObject for %q", lookedUp, profile.Username)
	}

	content, err := object.Display(fs)
	if err != nil {
		t.Fatalf("Display() error = %v", err)
	}
	for _, want := range []string{
		"Username: alice",
		"Display name: Alice Example",
		"Role: admin",
		"Joined: 2026-01-02 03:04:05",
		"Last seen: 2026-11-28 12:34",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("profile display is missing %q:\\n%s", want, content)
		}
	}
	for _, private := range []string{"ID:", "Status:", "Public key:", "Invite"} {
		if strings.Contains(content, private) {
			t.Errorf("profile display unexpectedly contains private field %q:\\n%s", private, content)
		}
	}
}

func TestUserDisplayShowsNeverWhenNeverSeen(t *testing.T) {
	users := &testUserSession{profiles: []service.UserProfile{{Username: "bob", Role: service.RoleMember}}}
	fs := virtualFilesystem{model: &sessionModel{users: users}}

	content, err := (userObject{username: "bob"}).Display(fs)
	if err != nil {
		t.Fatalf("Display() error = %v", err)
	}
	if !strings.Contains(content, "Last seen: never") {
		t.Errorf("profile display is missing %q:\n%s", "Last seen: never", content)
	}
}

func TestResolveReportsENOENTAndENOTDIR(t *testing.T) {
	dbDown := errors.New("db down")
	newFS := func(itemErr error) virtualFilesystem {
		model := &sessionModel{
			ctx:    context.Background(),
			boards: &testBoardService{},
			users:  &testUserSession{profiles: []service.UserProfile{{Username: "alice"}}},
			world:  &testWorldAccess{itemErr: itemErr},
		}
		return virtualFilesystem{model: model, root: rootNode()}
	}

	tests := []struct {
		name    string
		path    string
		itemErr error
		want    error
		message string // exact text; empty means "not checked"
	}{
		{name: "missing static child", path: "/nope", want: errNoEnt, message: "/nope: no such file or directory"},
		{name: "missing board", path: "/boards/missing", want: errNoEnt, message: "/boards/missing: no such file or directory"},
		{name: "missing user", path: "/users/missing", want: errNoEnt},
		{name: "missing child of a member", path: "/users/alice/nope", want: errNoEnt},
		{name: "missing item", path: "/chat/items/missing", want: errNoEnt},
		{name: "through a leaf", path: "/chat/items/lamp/x", want: errNotDir, message: "/chat/items/lamp: not a directory"},
		{name: "other lookup error", path: "/chat/items/lamp", itemErr: dbDown, want: dbDown},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fs := newFS(test.itemErr)
			_, err := fs.Resolve(fs.root, test.path)
			if !errors.Is(err, test.want) {
				t.Fatalf("Resolve(%q) error = %v, want %v", test.path, err, test.want)
			}
			if test.message != "" && err.Error() != test.message {
				t.Fatalf("Resolve(%q) message = %q, want %q", test.path, err.Error(), test.message)
			}
			if test.want == dbDown && errors.Is(err, errNoEnt) {
				t.Fatalf("a real lookup failure was reported as ENOENT: %v", err)
			}
		})
	}

	t.Run("children of a leaf", func(t *testing.T) {
		fs := newFS(nil)
		leaf, err := fs.Resolve(fs.root, "/chat/items/lamp")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fs.Children(leaf); !errors.Is(err, errNotDir) {
			t.Fatalf("Children(leaf) error = %v, want %v", err, errNotDir)
		}
	})
}

func TestCdToMissingPathReportsENOENT(t *testing.T) {
	m := &sessionModel{user: service.User{Role: service.RoleMember}, location: rootNode()}
	m.execute("cd /nope")
	if got := strings.Join(m.output, "\n"); !strings.Contains(got, "/nope: no such file or directory") {
		t.Fatalf("cd /nope output = %q, want an ENOENT message", got)
	}
}

func (s *testBoardService) BoardPermissions(context.Context, int) ([]service.PermissionSetting, error) {
	return nil, nil
}

func (s *testBoardService) TopicPermissions(context.Context, int) ([]service.PermissionSetting, error) {
	return nil, nil
}

func (s *testBoardService) SetBoardPermission(context.Context, int, string, service.DefaultAudience, []string) error {
	return nil
}

func (s *testBoardService) SetTopicPermission(context.Context, int, string, service.DefaultAudience, []string) error {
	return nil
}

func (w *testWorldAccess) CanEnterRoom(context.Context, int) error {
	return nil
}

func (w *testWorldAccess) RoomPermissions(context.Context, int) ([]service.PermissionSetting, error) {
	return nil, nil
}
