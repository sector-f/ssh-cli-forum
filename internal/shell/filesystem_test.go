package shell

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func TestFilesystemResolveNormalizesParentTraversalByWalkingPathTree(t *testing.T) {
	root := &pathNode{object: rootDirectory{}}
	fs := virtualFilesystem{root: root}

	got, err := fs.Resolve(context.Background(), root, "boards/..")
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
	thread := &pathNode{name: "42", object: threadObject{id: 42}, parent: board}

	got, err = fs.Resolve(context.Background(), thread, "../..")
	if err != nil {
		t.Fatal(err)
	}
	if got.Path() != "/boards" {
		t.Fatalf("Resolve(../..) = %s, want /boards", got.Path())
	}

	got, err = fs.Resolve(context.Background(), thread, "../../..")
	if err != nil {
		t.Fatal(err)
	}
	if got.Path() != "/" {
		t.Fatalf("Resolve(../../..) = %s, want /", got.Path())
	}
}

// GetItemBySlug knows one item, "lamp".
type testDirectoryObject struct {
	children map[string]filesystemObject
}

func (testDirectoryObject) Commands() []command { return nil }

func (l testDirectoryObject) Lookup(_ context.Context, _ virtualFilesystem, name string) (filesystemObject, error) {
	child, ok := l.children[name]
	if !ok {
		return nil, fmt.Errorf("no such test child: %s", name)
	}
	return child, nil
}

func (l testDirectoryObject) ReadDir(_ context.Context, _ virtualFilesystem) ([]filesystemEntry, error) {
	entries := make([]filesystemEntry, 0, len(l.children))
	for name, child := range l.children {
		entries = append(entries, filesystemEntry{name: name, object: child})
	}
	return entries, nil
}

type testLeafObject struct{}

func (testLeafObject) Commands() []command { return nil }

// addBoard creates a board "general" with the given number of threads by alice.
// The first thread gets the given number of replies, by bob. It returns the
// board's ID and the first thread's ID.
func addBoard(t *testing.T, f testForum, threads, replies int) (boardID, threadID int) {
	t.Helper()
	ctx := context.Background()
	check(t, f.store.CreateBoard(ctx, "general", "General Discussion", "A place for general threads."))
	board, err := f.store.GetBoardBySlug(ctx, "general")
	check(t, err)
	alice, bob := f.model("alice"), f.model("bob")
	for i := 1; i <= threads; i++ {
		id, err := alice.session.CreateThread(ctx, board.ID, fmt.Sprintf("Thread %03d", i), "Opening post")
		check(t, err)
		if i == 1 {
			threadID = id
		}
	}
	for i := 1; i <= replies; i++ {
		check(t, bob.session.CreateReply(ctx, threadID, fmt.Sprintf("Reply %03d", i)))
	}
	return board.ID, threadID
}

func TestBoardReadDirReturnsEveryThreadAcrossPages(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	boardID, _ := addBoard(t, f, 105, 0)

	entries, err := (boardObject{id: boardID}).ReadDir(context.Background(), f.model("bob").fs)
	check(t, err)
	if len(entries) != 105 {
		t.Fatalf("ReadDir returned %d threads, want 105", len(entries))
	}
}

func TestBoardsDirectoryDisplaysPreviousBoardTable(t *testing.T) {
	f := newTestForum(t)
	ctx := context.Background()
	check(t, f.store.CreateBoard(ctx, "general", "General Discussion", "A place for general threads."))
	check(t, f.store.CreateBoard(ctx, "development", "Development", ""))
	check(t, f.store.SetBoardStatus(ctx, "development", service.BoardArchived))

	content, err := (boardsDirectory{}).Display(context.Background(), f.model("admin").fs)
	check(t, err)
	for _, want := range []string{
		"SLUG         NAME                STATUS    DESCRIPTION",
		"general      General Discussion  active    A place for general threads.",
		"development  Development         archived",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("boards directory display is missing %q:\n%s", want, content)
		}
	}
}

func TestBoardAndThreadDisplayTheirOwnContent(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	boardID, threadID := addBoard(t, f, 105, 105)
	fs := f.model("bob").fs

	boardContent, err := boardObject{id: boardID}.Display(context.Background(), fs)
	check(t, err)
	for _, want := range []string{
		"General Discussion: A place for general threads.",
		"ID   THREAD", "Thread 001", "Thread 105",
	} {
		if !strings.Contains(boardContent, want) {
			t.Errorf("board content does not contain %q:\n%s", want, boardContent)
		}
	}

	threadContent, err := (threadObject{id: threadID}).Display(context.Background(), fs)
	check(t, err)
	for _, want := range []string{
		fmt.Sprintf("[%d] Thread 001", threadID), "alice:", "Opening post", "105 replies", "Reply 001", "Reply 105",
		"[1] bob · ", "[105] bob · ", // the numbers delete-reply takes
	} {
		if !strings.Contains(threadContent, want) {
			t.Errorf("thread content does not contain %q", want)
		}
	}
}

func TestUsersDirectoryUsesPublicProfiles(t *testing.T) {
	f := newTestForum(t, "alice")
	admin := f.model("admin")
	fs := admin.fs
	alice, err := f.store.GetUserByUsername(context.Background(), "alice")
	check(t, err)
	_, err = f.store.UpdateLastSeen(context.Background(), alice.ID)
	check(t, err)
	profile, err := admin.session.UserProfile(context.Background(), "alice")
	check(t, err)

	entries, err := (usersDirectory{}).ReadDir(context.Background(), fs)
	check(t, err)
	if len(entries) != 2 || entries[0].name != "admin" || entries[1].name != "alice" {
		t.Fatalf("ReadDir() = %#v, want admin and alice", entries)
	}
	object, ok := entries[1].object.(userObject)
	if !ok || object.username != "alice" {
		t.Fatalf("directory entry object = %#v, want a userObject for alice", entries[1].object)
	}
	lookedUp, err := (usersDirectory{}).Lookup(context.Background(), fs, "alice")
	check(t, err)
	if lookupObject, ok := lookedUp.(userObject); !ok || lookupObject.username != "alice" {
		t.Fatalf("Lookup() = %#v, want a userObject for alice", lookedUp)
	}

	content, err := object.Display(context.Background(), fs)
	check(t, err)
	for _, want := range []string{
		"Username: alice",
		"Role: member",
		"Joined: " + profile.JoinedAt.Format("2006-01-02 15:04 MST"),
		"Last seen: " + profile.LastSeenAt.Format("2006-01-02 15:04 MST"),
	} {
		if !strings.Contains(content, want) {
			t.Errorf("profile display is missing %q:\n%s", want, content)
		}
	}
	for _, private := range []string{"ID:", "Status:", "Public key:", "Invite"} {
		if strings.Contains(content, private) {
			t.Errorf("profile display unexpectedly contains private field %q:\n%s", private, content)
		}
	}
}

func TestResolveReportsENOENTAndENOTDIR(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	_, threadID := addBoard(t, f, 1, 0)
	thread := "/boards/general/" + strconv.Itoa(threadID)
	alice := f.model("alice")
	fs := alice.fs

	tests := []struct {
		name    string
		path    string
		want    error
		message string // the exact text, or empty to skip the check
	}{
		{name: "missing static child", path: "/nope", want: errNoEnt, message: "/nope: no such file or directory"},
		{name: "missing board", path: "/boards/missing", want: errNoEnt, message: "/boards/missing: no such file or directory"},
		{name: "missing thread", path: "/boards/general/999", want: errNoEnt},
		{name: "missing user", path: "/users/missing", want: errNoEnt},
		{name: "missing child of a member", path: "/users/alice/nope", want: errNoEnt},
		{name: "through a thread", path: thread + "/x", want: errNotDir, message: thread + ": not a directory"},
		{name: "through a room", path: "/chat/x", want: errNotDir, message: "/chat: not a directory"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := fs.Resolve(context.Background(), fs.root, test.path)
			if !errors.Is(err, test.want) {
				t.Fatalf("Resolve(%q) error = %v, want %v", test.path, err, test.want)
			}
			if test.message != "" && err.Error() != test.message {
				t.Fatalf("Resolve(%q) message = %q, want %q", test.path, err.Error(), test.message)
			}
		})
	}

	t.Run("children of a leaf", func(t *testing.T) {
		leaf, err := fs.Resolve(context.Background(), fs.root, thread)
		check(t, err)
		if _, err := fs.Children(context.Background(), leaf); !errors.Is(err, errNotDir) {
			t.Fatalf("Children(leaf) error = %v, want %v", err, errNotDir)
		}
	})

	t.Run("other lookup error", func(t *testing.T) {
		check(t, f.store.Close())
		_, err := fs.Resolve(context.Background(), fs.root, "/boards/general")
		if err == nil || errors.Is(err, errNoEnt) {
			t.Fatalf("a failed lookup was reported as %v, want a real error", err)
		}
	})
}

func TestBoardShowsItsStatusOnlyWhenArchived(t *testing.T) {
	f := newTestForum(t, "alice", "bob")
	addBoard(t, f, 0, 0)
	alice := f.model("alice")

	active := run(alice, "show /boards/general")
	if strings.Contains(active, "Status") || !strings.Contains(active, "No threads yet. Type 'new' to start one.") {
		t.Errorf("an active, empty board shows:\n%s", active)
	}
	check(t, f.store.SetBoardStatus(context.Background(), "general", service.BoardArchived))
	if got := run(alice, "show /boards/general"); !strings.Contains(got, "Status: archived") {
		t.Errorf("an archived board shows:\n%s", got)
	}
}

func TestFormatTime(t *testing.T) {
	fs := virtualFilesystem{timezone: time.UTC}
	if got := fs.formatTime(time.Time{}); got != "never" {
		t.Errorf("formatTime(zero) = %q, want never", got)
	}
	at := time.Date(2026, 12, 6, 14, 5, 59, 0, time.UTC)
	if got, want := fs.formatTime(at), "2026-12-06 14:05 UTC"; got != want {
		t.Errorf("formatTime(%v) = %q, want %q", at, got, want)
	}
	fs.timezone = time.FixedZone("EST", -5*60*60)
	if got, want := fs.formatTime(at), "2026-12-06 09:05 EST"; got != want {
		t.Errorf("formatTime(%v) in EST = %q, want %q", at, got, want)
	}
}
