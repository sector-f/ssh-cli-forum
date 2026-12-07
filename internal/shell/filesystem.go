package shell

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// The virtual filesystem reports path problems with these, in the style of Unix
// ENOENT and ENOTDIR, so callers can test them with errors.Is.
var (
	errNoEnt  = errors.New("no such file or directory") // ENOENT
	errNotDir = errors.New("not a directory")           // ENOTDIR
)

// filesystemObject is anything exposed in the virtual filesystem: a directory,
// a displayable resource, or both. An object never knows the path at which it
// is exposed, because pathNode holds the paths.
type filesystemObject interface {
	// Commands returns the commands that become available while this object is
	// the current location, such as "new" inside a board. Return nil when the
	// object adds no location-specific commands.
	Commands() []command
}

// directory is an object that resolves and enumerates its own children.
type directory interface {
	filesystemObject
	// Lookup resolves one child by its exact name and returns the object exposed
	// under it, or an error (such as errNoEnt) when there is none. It runs
	// once per path component while navigating, so it should fetch just the named
	// child rather than enumerating every child.
	Lookup(context.Context, virtualFilesystem, string) (filesystemObject, error)
	// ReadDir returns every child, in display order, as one filesystemEntry each.
	// It backs "ls" and path completion.
	ReadDir(context.Context, virtualFilesystem) ([]filesystemEntry, error)
}

// A displayable stores only an ID or slug and loads the current record in Display.
type displayable interface {
	filesystemObject
	// Display loads this object's current state from the service and returns the
	// content "show" prints for it. An empty string means there is nothing to
	// show.
	Display(context.Context, virtualFilesystem) (string, error)
}

// permissioned is an optional interface for an object whose permissions the
// "access" command can show and change.
type permissioned interface {
	filesystemObject
	// Permissions returns this object's configurable permissions with their
	// current rules, in display order.
	Permissions(context.Context, virtualFilesystem) ([]service.PermissionSetting, error)
	// SetPermission changes one permission, identified by a key that the object
	// itself advertised. The object rejects any key that it does not own.
	SetPermission(ctx context.Context, fs virtualFilesystem, key string, base service.Audience, except []string) error
}

// enterable is an optional interface for an object that decides who may navigate
// onto it.
type enterable interface {
	filesystemObject
	CanEnter(context.Context, virtualFilesystem) error
}

var (
	_ directory = (*rootDirectory)(nil)

	_ displayable  = (*roomObject)(nil)
	_ permissioned = (*roomObject)(nil)
	_ enterable    = (*roomObject)(nil)

	_ directory   = (*boardsDirectory)(nil)
	_ displayable = (*boardsDirectory)(nil)

	_ directory    = (*boardObject)(nil)
	_ displayable  = (*boardObject)(nil)
	_ permissioned = (*boardObject)(nil)

	_ displayable  = (*threadObject)(nil)
	_ permissioned = (*threadObject)(nil)

	_ directory   = (*messagesDirectory)(nil)
	_ displayable = (*messagesDirectory)(nil)
	_ displayable = (*conversationObject)(nil)

	_ directory = (*usersDirectory)(nil)

	_ directory   = (*userObject)(nil)
	_ displayable = (*userObject)(nil)
)

// usersDirectory lists the members. It is a dynamic directory, so its children
// come from the database.
type usersDirectory struct{}

func (d usersDirectory) Commands() []command { return nil }

func (d usersDirectory) Lookup(ctx context.Context, fs virtualFilesystem, name string) (filesystemObject, error) {
	// Confirm that the account exists, so that navigation fails on a bad name.
	// The object keeps only the username and reloads the profile when it is
	// displayed.
	if _, err := fs.session.UserProfile(ctx, name); err != nil {
		return nil, err
	}
	return userObject{username: name}, nil
}

func (d usersDirectory) ReadDir(ctx context.Context, fs virtualFilesystem) ([]filesystemEntry, error) {
	profiles, err := fs.session.ListUserProfiles(ctx)
	if err != nil {
		return nil, err
	}

	entries := make([]filesystemEntry, 0, len(profiles))
	for _, profile := range profiles {
		entries = append(entries, filesystemEntry{
			name:   profile.Username,
			object: userObject{username: profile.Username},
		})
	}
	return entries, nil
}

// userObject is one member. It holds the member's room and, if the member is
// the viewer, their conversations. It is a dynamic directory, so its children
// come from the database.
type userObject struct {
	username string
}

func (u userObject) Commands() []command { return nil }

func (u userObject) Lookup(ctx context.Context, fs virtualFilesystem, name string) (filesystemObject, error) {
	switch name {
	case "room":
		room, err := u.room(ctx, fs)
		if err != nil {
			return nil, err
		}
		return room.object, nil
	case "messages":
		// Only your own conversations are visible.
		if !u.isViewer(fs) {
			return nil, errNoEnt
		}
		return messagesDirectory{}, nil
	default:
		return nil, errNoEnt
	}
}

func (u userObject) ReadDir(ctx context.Context, fs virtualFilesystem) ([]filesystemEntry, error) {
	room, err := u.room(ctx, fs)
	if err != nil {
		return nil, err
	}
	entries := []filesystemEntry{room}
	if u.isViewer(fs) {
		entries = append(entries, filesystemEntry{name: "messages", object: messagesDirectory{}})
	}
	return entries, nil
}

func (u userObject) isViewer(fs virtualFilesystem) bool {
	return strings.EqualFold(u.username, fs.username)
}

func (u userObject) room(ctx context.Context, fs virtualFilesystem) (filesystemEntry, error) {
	room, err := fs.session.UserRoom(ctx, u.username)
	if err != nil {
		return filesystemEntry{}, err
	}
	return filesystemEntry{name: "room", object: roomObject{id: room.ID}}, nil
}

func (u userObject) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	profile, err := fs.session.UserProfile(ctx, u.username)
	if err != nil {
		return "", err
	}
	var content strings.Builder
	fmt.Fprintf(&content, "Username: %s\n", profile.Username)
	fmt.Fprintf(&content, "Role: %s\n", profile.Role)
	fmt.Fprintf(&content, "Joined: %s\n", fs.formatTime(profile.JoinedAt))
	if profile.Online {
		content.WriteString("Last seen: online now")
	} else {
		fmt.Fprintf(&content, "Last seen: %s", fs.formatTime(profile.LastSeenAt))
	}
	if profile.Bio != "" {
		content.WriteString("\n\n" + profile.Bio)
	}
	return content.String(), nil
}

// pathNode is one name in the virtual filesystem tree. The same object can be
// wrapped by different nodes without the object carrying path or parent state.
type pathNode struct {
	name   string
	object filesystemObject
	parent *pathNode
}

func (n *pathNode) Path() string {
	if n == nil || n.parent == nil {
		return "/"
	}
	return path.Join(n.parent.Path(), n.name)
}

func (n *pathNode) Parent() *pathNode {
	if n == nil {
		return nil
	}
	return n.parent
}

type filesystemEntry struct {
	name   string
	object filesystemObject
}

// virtualFilesystem is the tree of boards, threads, rooms and members that
// cd, ls and show move around in, as one member sees it.
type virtualFilesystem struct {
	session  *service.Session
	username string // the member looking
	root     *pathNode
	timezone *time.Location // the zone the member's times are shown in
}

// formatTime shows t in the member's time zone, or "never" for the zero time.
func (fs virtualFilesystem) formatTime(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.In(fs.timezone).Format("2006-01-02 15:04 MST")
}

// lookupIn finds a child in a fixed list of entries.
func lookupIn(entries []filesystemEntry, name string) (filesystemObject, error) {
	for _, e := range entries {
		if e.name == name {
			return e.object, nil
		}
	}
	return nil, errNoEnt
}

// rootDirectory is the top of the tree. It is a static directory, so its
// children are fixed.
type rootDirectory struct {
	currentUsername string
}

func (rootDirectory) Commands() []command { return nil }

func (r rootDirectory) ReadDir(_ context.Context, _ virtualFilesystem) ([]filesystemEntry, error) {
	return []filesystemEntry{
		{name: "boards", object: boardsDirectory{}},
		{name: "users", object: usersDirectory{}},
		{name: "chat", object: roomObject{id: service.ChatRoomID}},
		{name: "self", object: userObject{username: r.currentUsername}},
	}, nil
}

func (r rootDirectory) Lookup(ctx context.Context, fs virtualFilesystem, name string) (filesystemObject, error) {
	entries, _ := r.ReadDir(ctx, fs)
	return lookupIn(entries, name)
}

// roomObject is a member's personal room or the chat room. Both are the same
// kind of object and differ only in their data. A room is a leaf in the tree.
// Its items appear in the output of look and show, and members refer to items
// by name in examine and remove-item.
type roomObject struct {
	id int
}

func (roomObject) Commands() []command { return roomCommands() }

func (r roomObject) CanEnter(ctx context.Context, fs virtualFilesystem) error {
	return fs.session.CanEnterRoom(ctx, r.id)
}

func (r roomObject) Permissions(ctx context.Context, fs virtualFilesystem) ([]service.PermissionSetting, error) {
	return fs.session.RoomPermissions(ctx, r.id)
}

func (r roomObject) SetPermission(ctx context.Context, fs virtualFilesystem, key string, base service.Audience, except []string) error {
	return fs.session.SetRoomPermission(ctx, r.id, key, base, except)
}

func (r roomObject) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	return r.render(ctx, fs, true)
}

// render describes the room: its title, description, items and people, and the
// permission rules when withPermissions is set.
func (r roomObject) render(ctx context.Context, fs virtualFilesystem, withPermissions bool) (string, error) {
	room, err := fs.session.Room(ctx, r.id)
	if err != nil {
		return "", err
	}
	items, err := fs.session.ListItems(ctx, r.id)
	if err != nil {
		return "", err
	}
	occupants, err := fs.session.Occupants(ctx, r.id)
	if err != nil {
		return "", err
	}

	var content strings.Builder
	title := room.Title()
	fmt.Fprintf(&content, "%s\n%s\n", title, strings.Repeat("-", len([]rune(title))))
	if room.Description != "" {
		fmt.Fprintf(&content, "%s\n", room.Description)
	}
	if withPermissions {
		settings, err := r.Permissions(ctx, fs)
		if err != nil {
			return "", err
		}
		writePermissions(&content, settings)
	}
	content.WriteString("\nItems:\n")
	if len(items) == 0 {
		content.WriteString("  (none)\n")
	} else {
		for _, item := range items {
			// The slug is what examine and remove-item take.
			if item.Slug != item.Name {
				fmt.Fprintf(&content, "  %s (%s)\n", item.Name, item.Slug)
			} else {
				fmt.Fprintf(&content, "  %s\n", item.Name)
			}
		}
	}
	content.WriteString("People:\n")
	if len(occupants) == 0 {
		content.WriteString("  (none)\n")
	} else {
		for _, occupant := range occupants {
			fmt.Fprintf(&content, "  %s\n", occupant.Username)
		}
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

// boardsDirectory lists the boards. It is a dynamic directory, so its children
// come from the database.
type boardsDirectory struct{}

func (boardsDirectory) Commands() []command { return nil }

// Display returns the board listing as a table.
func (boardsDirectory) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	boards, err := fs.session.ListBoards(ctx)
	if err != nil {
		return "", err
	}
	if len(boards) == 0 {
		return "No boards have been created.", nil
	}

	rows := [][]string{{"SLUG", "NAME", "STATUS", "DESCRIPTION"}}
	for _, board := range boards {
		rows = append(rows, []string{board.Slug, board.Name, board.Status, board.Description})
	}
	return strings.Join(columns(rows), "\n"), nil
}

func (boardsDirectory) Lookup(ctx context.Context, fs virtualFilesystem, name string) (filesystemObject, error) {
	board, err := fs.session.BoardBySlug(ctx, name)
	if err != nil {
		return nil, err
	}
	return boardObject{id: board.ID}, nil
}

func (boardsDirectory) ReadDir(ctx context.Context, fs virtualFilesystem) ([]filesystemEntry, error) {
	boards, err := fs.session.ListBoards(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(boards))
	for _, board := range boards {
		entries = append(entries, filesystemEntry{
			name:   board.Slug,
			object: boardObject{id: board.ID},
		})
	}
	return entries, nil
}

// boardObject is one board, which holds its threads. It is a dynamic directory,
// so its children come from the database.
type boardObject struct {
	id int
}

func (boardObject) Commands() []command { return boardCommands() }

func (b boardObject) Permissions(ctx context.Context, fs virtualFilesystem) ([]service.PermissionSetting, error) {
	return fs.session.BoardPermissions(ctx, b.id)
}

func (b boardObject) SetPermission(ctx context.Context, fs virtualFilesystem, key string, base service.Audience, except []string) error {
	return fs.session.SetBoardPermission(ctx, b.id, key, base, except)
}

func (b boardObject) Lookup(ctx context.Context, fs virtualFilesystem, name string) (filesystemObject, error) {
	id, err := strconv.Atoi(name)
	if err != nil {
		return nil, errNoEnt
	}
	thread, err := fs.session.Thread(ctx, id)
	if err != nil {
		return nil, err
	}
	if thread.BoardID != b.id {
		return nil, errNoEnt
	}
	return threadObject{id: id}, nil
}

func (b boardObject) ReadDir(ctx context.Context, fs virtualFilesystem) ([]filesystemEntry, error) {
	threads, err := fs.session.ListThreads(ctx, b.id)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(threads))
	for _, thread := range threads {
		entries = append(entries, filesystemEntry{
			name:   strconv.Itoa(thread.ID),
			object: threadObject{id: thread.ID},
		})
	}
	return entries, nil
}

// Display returns the board metadata followed by its threads. The directory
// entries remain independently available through ls and path navigation.
func (b boardObject) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	board, err := fs.session.Board(ctx, b.id)
	if err != nil {
		return "", err
	}

	var content strings.Builder
	if board.Description != "" {
		fmt.Fprintf(&content, "%s: %s\n", board.Name, board.Description)
	} else {
		fmt.Fprintf(&content, "%s\n", board.Name)
	}
	if board.Status == service.BoardArchived {
		content.WriteString("Status: archived\n")
	}
	settings, err := b.Permissions(ctx, fs)
	if err != nil {
		return "", err
	}
	writePermissions(&content, settings)

	threads, err := fs.session.ListThreads(ctx, b.id)
	if err != nil {
		return "", err
	}

	if len(threads) == 0 {
		content.WriteString("No threads yet. Type 'new' to start one.")
		return strings.TrimRight(content.String(), "\n"), nil
	}

	rows := [][]string{{"ID", "THREAD", "REPLIES", "LAST ACTIVITY"}}
	for _, thread := range threads {
		rows = append(rows, []string{
			strconv.Itoa(thread.ID), truncate(thread.Title, 46), strconv.Itoa(thread.ReplyCount), relativeTime(thread.LastActivityAt),
		})
	}
	content.WriteString(strings.Join(columns(rows), "\n"))
	return content.String(), nil
}

type threadObject struct {
	id int
}

func (threadObject) Commands() []command { return threadCommands() }

func (t threadObject) Permissions(ctx context.Context, fs virtualFilesystem) ([]service.PermissionSetting, error) {
	return fs.session.ThreadPermissions(ctx, t.id)
}

func (t threadObject) SetPermission(ctx context.Context, fs virtualFilesystem, key string, base service.Audience, except []string) error {
	return fs.session.SetThreadPermission(ctx, t.id, key, base, except)
}

// Display returns the thread's opening post and all replies.
func (t threadObject) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	thread, err := fs.session.Thread(ctx, t.id)
	if err != nil {
		return "", err
	}

	replies, err := fs.session.ListReplies(ctx, t.id)
	if err != nil {
		return "", err
	}

	var content strings.Builder
	separator := strings.Repeat("-", 72)
	fmt.Fprintf(&content, "[%d] %s\n", thread.ID, thread.Title)
	fmt.Fprintf(&content, "Started by %s · %s · %s\n",
		thread.Author.Username, fs.formatTime(thread.CreatedAt), plural(len(replies), "reply", "replies"))
	settings, err := t.Permissions(ctx, fs)
	if err != nil {
		return "", err
	}
	writePermissions(&content, settings)
	fmt.Fprintf(&content, "%s\n", separator)
	fmt.Fprintf(&content, "%s:\n", thread.Author.Username)
	fmt.Fprintf(&content, "%s\n", thread.Body)
	fmt.Fprintf(&content, "%s\n", separator)
	for _, reply := range replies {
		fmt.Fprintf(&content, "[%d] %s · %s\n",
			reply.ID, reply.Author.Username, fs.formatTime(reply.PostedAt))
		fmt.Fprintf(&content, "%s\n", reply.Body)
		fmt.Fprintf(&content, "%s\n", separator)
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

// messagesDirectory holds the viewer's own conversations, named by their IDs.
// It exists only under the viewer's own user directory. It is a dynamic
// directory, so its children come from the database.
type messagesDirectory struct{}

func (messagesDirectory) Commands() []command { return messagesDirectoryCommands() }

// Display lists the conversations as a table, most recently active first.
func (d messagesDirectory) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	listings, err := fs.session.ListConversations(ctx)
	if err != nil {
		return "", err
	}
	if len(listings) == 0 {
		return "No conversations.", nil
	}
	rows := [][]string{{"ID", "WITH", "MESSAGES", "LAST ACTIVITY", "SUBJECT"}}
	for _, listing := range listings {
		id := strconv.Itoa(listing.ID)
		if listing.Unread {
			id = "*" + id
		}
		rows = append(rows, []string{
			id, listing.OtherUsername, strconv.Itoa(listing.MessageCount),
			fs.formatTime(listing.LastActivityAt), listing.Subject,
		})
	}
	return strings.Join(columns(rows), "\n"), nil
}

func (d messagesDirectory) ReadDir(ctx context.Context, fs virtualFilesystem) ([]filesystemEntry, error) {
	listings, err := fs.session.ListConversations(ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(listings))
	for _, listing := range listings {
		entries = append(entries, filesystemEntry{
			name:   strconv.Itoa(listing.ID),
			object: conversationObject{id: listing.ID},
		})
	}
	return entries, nil
}

func (d messagesDirectory) Lookup(ctx context.Context, fs virtualFilesystem, name string) (filesystemObject, error) {
	id, err := strconv.Atoi(name)
	if err != nil || id < 1 {
		return nil, errNoEnt
	}
	if _, err := fs.session.Conversation(ctx, id); err != nil {
		return nil, err
	}
	return conversationObject{id: id}, nil
}

// conversationObject is one of the viewer's conversations, identified by its ID.
type conversationObject struct {
	id int
}

func (conversationObject) Commands() []command { return conversationCommands() }

// Display returns the subject and every message.
func (c conversationObject) Display(ctx context.Context, fs virtualFilesystem) (string, error) {
	conversation, err := fs.session.Conversation(ctx, c.id)
	if err != nil {
		return "", err
	}

	messages, err := fs.session.ListMessages(ctx, c.id)
	if err != nil {
		return "", err
	}
	if err := fs.session.MarkConversationRead(ctx, c.id); err != nil {
		return "", err
	}

	var content strings.Builder
	separator := strings.Repeat("-", 72)
	fmt.Fprintf(&content, "[%d] %s\n", conversation.ID, conversation.Subject)
	fmt.Fprintf(&content, "Started by %s · %s · %s\n",
		conversation.StartedBy.Username, fs.formatTime(conversation.CreatedAt),
		plural(len(messages), "message", "messages"))
	fmt.Fprintf(&content, "%s\n", separator)
	for _, message := range messages {
		fmt.Fprintf(&content, "%s · %s\n", message.Author.Username, fs.formatTime(message.PostedAt))
		fmt.Fprintf(&content, "%s\n", message.Body)
		fmt.Fprintf(&content, "%s\n", separator)
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

func (sh *shell) currentBoard() (boardObject, bool) {
	board, ok := sh.location.object.(boardObject)
	return board, ok
}

func (sh *shell) currentThread() (threadObject, bool) {
	thread, ok := sh.location.object.(threadObject)
	return thread, ok
}

// Resolve interprets a path by calling each directory's Lookup in turn. It
// resolves a relative path from base and an absolute path from the root.
func (fs virtualFilesystem) Resolve(ctx context.Context, base *pathNode, target string) (*pathNode, error) {
	if target == "" {
		return base, nil
	}
	if base == nil {
		base = fs.root
	}

	current := base
	if path.IsAbs(target) {
		current = fs.root
	}
	for _, component := range strings.Split(target, "/") {
		switch component {
		case "", ".":
			continue
		case "..":
			if parent := current.Parent(); parent != nil {
				current = parent
			}
		default:
			dir, ok := current.object.(directory)
			if !ok {
				return nil, fmt.Errorf("%s: %w", current.Path(), errNotDir)
			}
			object, err := dir.Lookup(ctx, fs, component)
			if isNotFound(err) {
				return nil, fmt.Errorf("%s: %w", path.Join(current.Path(), component), errNoEnt)
			}
			if err != nil {
				return nil, err
			}
			if gate, ok := object.(enterable); ok {
				if err := gate.CanEnter(ctx, fs); err != nil {
					return nil, fmt.Errorf("%s: %w", path.Join(current.Path(), component), err)
				}
			}
			current = &pathNode{name: component, object: object, parent: current}
		}
	}
	return current, nil
}

// Children enumerates a directory and attaches each returned object to a new
// path node. The directory object itself remains unaware of the resulting path.
func (fs virtualFilesystem) Children(ctx context.Context, parent *pathNode) ([]*pathNode, error) {
	dir, ok := parent.object.(directory)
	if !ok {
		return nil, fmt.Errorf("%s: %w", parent.Path(), errNotDir)
	}
	entries, err := dir.ReadDir(ctx, fs)
	if err != nil {
		return nil, err
	}
	children := make([]*pathNode, 0, len(entries))
	for _, entry := range entries {
		children = append(children, &pathNode{
			name: entry.name, object: entry.object, parent: parent,
		})
	}
	return children, nil
}

// isNotFound reports whether a Lookup failed because the thing does not exist, as
// opposed to a real failure such as a database error.
func isNotFound(err error) bool {
	for _, notFound := range []error{
		errNoEnt, service.ErrBoardNotFound, service.ErrThreadNotFound,
		service.ErrRoomNotFound, service.ErrItemNotFound, service.ErrUserNotFound,
		service.ErrConversationNotFound,
	} {
		if errors.Is(err, notFound) {
			return true
		}
	}
	return false
}

// isDirectory reports whether object can be navigated into.
func isDirectory(object filesystemObject) bool {
	_, ok := object.(directory)
	return ok
}
