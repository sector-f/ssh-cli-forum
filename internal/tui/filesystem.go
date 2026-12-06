package tui

import (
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

// filesystemObject is anything exposed in the virtual filesystem — a directory,
// a displayable resource, or both. An object never knows the path at which it is
// exposed; paths live in pathNode, so the same object can appear at several
// locations. A new resource type implements filesystemObject plus whichever of
// the optional interfaces below fit it: directory or staticDirectory to be
// navigable, displayable for "show", and inheritedCommandProvider to lend
// commands to its subtree.
type filesystemObject interface {
	// Commands returns the commands that become available while this object is
	// the current location, such as "new" inside a board. Return nil when the
	// object adds no location-specific commands.
	Commands() []command
}

// directory is a service-backed directory that resolves and enumerates its own
// children. Implement it when resolving a single child is cheaper than listing
// every child or needs its own query — for example looking a room up by slug
// rather than scanning all rooms. A directory whose children are a fixed,
// in-memory set should implement the simpler staticDirectory instead.
type directory interface {
	filesystemObject
	// Lookup resolves one child by its exact name and returns the object exposed
	// under it, or an error (such as errNoEnt) when there is none. It runs
	// once per path component while navigating, so it should fetch just the named
	// child rather than enumerating every child.
	Lookup(virtualFilesystem, string) (filesystemObject, error)
	// ReadDir returns every child, in display order, as one filesystemEntry each.
	// It backs "ls" and path completion.
	ReadDir(virtualFilesystem) ([]filesystemEntry, error)
}

// staticDirectory is a directory whose children are a fixed set known without
// I/O. It declares them once in Children; the filesystem derives both name
// resolution and listing from that single list, so a static directory cannot
// list a child it cannot resolve, or resolve one it would not list.
type staticDirectory interface {
	filesystemObject
	// Children returns the complete, fixed set of children in display order. It
	// backs both listing the directory and resolving a child by name, so it must
	// not depend on I/O or on which of the two operations is in progress.
	Children() []filesystemEntry
}

// displayable is a filesystemObject that "show" can render. A directory may also
// be displayable — a board both lists its topics and shows its description — so
// the two interfaces are independent.
//
// A displayable stores only the immutable identity it needs to find itself again
// (an id or slug), never a snapshot of its mutable fields. Display loads the
// current record from the service every time. This is why "show" cannot print
// stale data: there is no captured field for it to read instead of reloading, so
// freshness is a property of the type's shape rather than a rule each Display has
// to remember.
type displayable interface {
	filesystemObject
	// Display loads this object's current state from the service and returns the
	// content "show" prints for it. An empty string means there is nothing to
	// show.
	Display(virtualFilesystem) (string, error)
}

// inheritedCommandProvider is an optional interface for a directory whose
// commands should stay available throughout its subtree, not only while it is
// the current location — for example the world "room" commands remain usable
// inside a room's items/ directory.
type inheritedCommandProvider interface {
	// InheritedCommands returns the commands propagated to every descendant
	// location. It does not affect the commands each child owns via Commands.
	InheritedCommands() []command
}

// permissioned is an optional interface for an object whose permissions the
// "access" command can show and change.
type permissioned interface {
	filesystemObject
	// Permissions returns this object's configurable permissions with their
	// current rules, in display order.
	Permissions(virtualFilesystem) ([]service.PermissionSetting, error)
	// SetPermission changes one permission, identified by a key the object itself
	// advertised; the object rejects a key it does not own.
	SetPermission(fs virtualFilesystem, key string, base service.DefaultAudience, except []string) error
}

// enterable is an optional interface for an object that decides who may navigate
// onto it. Resolve consults it, so whatever it refuses can't be reached by cd,
// ls, show or path completion.
type enterable interface {
	filesystemObject
	CanEnter(virtualFilesystem) error
}

var (
	_ staticDirectory = (*rootDirectory)(nil)

	_ staticDirectory          = (*roomObject)(nil)
	_ displayable              = (*roomObject)(nil)
	_ inheritedCommandProvider = (*roomObject)(nil)
	_ permissioned             = (*roomObject)(nil)
	_ enterable                = (*roomObject)(nil)

	_ directory   = (*itemsDirectory)(nil)
	_ displayable = (*itemObject)(nil)

	_ directory   = (*boardsDirectory)(nil)
	_ displayable = (*boardsDirectory)(nil)

	_ directory    = (*boardObject)(nil)
	_ displayable  = (*boardObject)(nil)
	_ permissioned = (*boardObject)(nil)

	_ displayable  = (*topicObject)(nil)
	_ permissioned = (*topicObject)(nil)

	_ directory   = (*messagesDirectory)(nil)
	_ displayable = (*messagesDirectory)(nil)
	_ displayable = (*conversationObject)(nil)

	_ directory = (*usersDirectory)(nil)

	_ directory   = (*userObject)(nil)
	_ displayable = (*userObject)(nil)
)

type usersDirectory struct{}

func (d usersDirectory) Commands() []command { return nil }

func (d usersDirectory) Lookup(fs virtualFilesystem, name string) (filesystemObject, error) {
	users, err := fs.userSession()
	if err != nil {
		return nil, err
	}
	// Confirm the account exists so navigation fails on a bad name; the object
	// keeps only the username and reloads the profile when displayed.
	if _, err := users.GetUserProfileByUsername(fs.model.ctx, name); err != nil {
		return nil, err
	}
	return userObject{username: name}, nil
}

func (d usersDirectory) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	users, err := fs.userSession()
	if err != nil {
		return nil, err
	}
	profiles, err := users.ListUserProfiles(fs.model.ctx)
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

type userObject struct {
	username string
}

func (u userObject) Commands() []command { return nil }

func (u userObject) Lookup(fs virtualFilesystem, name string) (filesystemObject, error) {
	switch name {
	case "room":
		room, err := u.room(fs)
		if err != nil {
			return nil, err
		}
		return room.object, nil
	case "messages":
		return messagesDirectory{owner: u.username}, nil
	default:
		return nil, errNoEnt
	}
}

func (u userObject) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	room, err := u.room(fs)
	if err != nil {
		return nil, err
	}
	return []filesystemEntry{room, {name: "messages", object: messagesDirectory{owner: u.username}}}, nil
}

func (u userObject) room(fs virtualFilesystem) (filesystemEntry, error) {
	world, err := fs.worldSession()
	if err != nil {
		return filesystemEntry{}, err
	}
	room, err := world.UserRoom(fs.model.ctx, u.username)
	if err != nil {
		return filesystemEntry{}, err
	}
	return filesystemEntry{name: "room", object: roomObject{id: room.ID}}, nil
}

func (u userObject) Display(fs virtualFilesystem) (string, error) {
	users, err := fs.userSession()
	if err != nil {
		return "", err
	}
	profile, err := users.GetUserProfileByUsername(fs.model.ctx, u.username)
	if err != nil {
		return "", err
	}
	var content strings.Builder
	fmt.Fprintf(&content, "Username: %s\n", profile.Username)
	if profile.DisplayName != "" {
		fmt.Fprintf(&content, "Display name: %s\n", profile.DisplayName)
	}
	fmt.Fprintf(&content, "Role: %s\n", profile.Role)
	fmt.Fprintf(&content, "Joined: %s\n", profile.JoinedAt.Format(time.DateTime))
	if profile.LastSeenAt.IsZero() {
		content.WriteString("Last seen: never")
	} else {
		fmt.Fprintf(&content, "Last seen: %s", profile.LastSeenAt.Format("2006-01-02 15:04"))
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

type virtualFilesystem struct {
	model *sessionModel
	root  *pathNode
}

// boardSession, worldSession, and userSession return the service backing a
// filesystem operation, or a clear "unavailable" error when the session is not
// wired to one. Every Lookup, ReadDir, and Display goes through one of these, so
// the availability guard lives in a single place and each caller is left with
// just a reload-and-format body.
func (fs virtualFilesystem) boardSession() (service.BoardSession, error) {
	if fs.model == nil || fs.model.boards == nil {
		return nil, fmt.Errorf("forum service is unavailable")
	}
	return fs.model.boards, nil
}

func (fs virtualFilesystem) worldSession() (service.WorldAccess, error) {
	if fs.model == nil || fs.model.world == nil {
		return nil, fmt.Errorf("world service is unavailable")
	}
	return fs.model.world, nil
}

func (fs virtualFilesystem) conversationSession() (service.ConversationAccess, error) {
	if fs.model == nil || fs.model.conversations == nil {
		return nil, fmt.Errorf("conversation service is unavailable")
	}
	return fs.model.conversations, nil
}

func (fs virtualFilesystem) userSession() (service.UserSession, error) {
	if fs.model == nil || fs.model.users == nil {
		return nil, fmt.Errorf("account service is unavailable")
	}
	return fs.model.users, nil
}

// lookupChild resolves one child of a navigable object by name, bridging the two
// directory kinds: a directory resolves its own child, while a staticDirectory's
// child is found in its fixed Children list. Callers confirm the object is
// navigable (isDirectory) first; a non-directory is reported defensively.
func lookupChild(fs virtualFilesystem, object filesystemObject, name string) (filesystemObject, error) {
	switch dir := object.(type) {
	case directory:
		return dir.Lookup(fs, name)
	case staticDirectory:
		for _, child := range dir.Children() {
			if child.name == name {
				return child.object, nil
			}
		}
		return nil, errNoEnt
	default:
		return nil, errNotDir
	}
}

// childEntries enumerates the children of a navigable object, bridging the two
// directory kinds. Callers confirm the object is navigable (isDirectory) first.
func childEntries(fs virtualFilesystem, object filesystemObject) ([]filesystemEntry, error) {
	switch dir := object.(type) {
	case directory:
		return dir.ReadDir(fs)
	case staticDirectory:
		return dir.Children(), nil
	default:
		return nil, errNotDir
	}
}

type rootDirectory struct {
	currentUsername string
}

func (rootDirectory) Commands() []command { return nil }

func (r rootDirectory) Children() []filesystemEntry {
	return []filesystemEntry{
		{name: "boards", object: boardsDirectory{}},
		{name: "users", object: usersDirectory{}},
		{name: "chat", object: roomObject{id: service.WorldCommonsID}},
		{name: "self", object: userObject{username: r.currentUsername}},
	}
}

// roomObject is a member's personal room or the commons; they are the same kind of
// thing and differ only in their data.
type roomObject struct {
	id int
}

func (roomObject) Commands() []command { return roomCommands() }

func (roomObject) InheritedCommands() []command { return roomCommands() }

func (r roomObject) CanEnter(fs virtualFilesystem) error {
	world, err := fs.worldSession()
	if err != nil {
		return err
	}
	return world.CanEnterRoom(fs.model.ctx, r.id)
}

func (r roomObject) Permissions(fs virtualFilesystem) ([]service.PermissionSetting, error) {
	world, err := fs.worldSession()
	if err != nil {
		return nil, err
	}
	return world.RoomPermissions(fs.model.ctx, r.id)
}

func (r roomObject) SetPermission(fs virtualFilesystem, key string, base service.DefaultAudience, except []string) error {
	world, err := fs.worldSession()
	if err != nil {
		return err
	}
	return world.SetRoomPermission(fs.model.ctx, r.id, key, base, except)
}

func (r roomObject) Children() []filesystemEntry {
	return []filesystemEntry{
		{name: "items", object: itemsDirectory{roomID: r.id}},
	}
}

func (r roomObject) Display(fs virtualFilesystem) (string, error) {
	world, err := fs.worldSession()
	if err != nil {
		return "", err
	}
	room, err := world.Room(fs.model.ctx, r.id)
	if err != nil {
		return "", err
	}
	items, err := world.ListItems(fs.model.ctx, r.id)
	if err != nil {
		return "", err
	}
	occupants, err := world.Occupants(fs.model.ctx, r.id)
	if err != nil {
		return "", err
	}

	settings, err := r.Permissions(fs)
	if err != nil {
		return "", err
	}

	var content strings.Builder
	title := room.Title()
	fmt.Fprintf(&content, "%s\n%s\n", title, strings.Repeat("-", len([]rune(title))))
	if room.Description != "" {
		fmt.Fprintf(&content, "%s\n", room.Description)
	}
	writePermissions(&content, settings)
	content.WriteString("\nItems:\n")
	if len(items) == 0 {
		content.WriteString("  (none)\n")
	} else {
		for _, item := range items {
			fmt.Fprintf(&content, "  %s\n", item.Name)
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

type itemsDirectory struct {
	roomID int
}

func (itemsDirectory) Commands() []command { return nil }

func (d itemsDirectory) Lookup(fs virtualFilesystem, name string) (filesystemObject, error) {
	world, err := fs.worldSession()
	if err != nil {
		return nil, err
	}
	item, err := world.GetItemBySlug(fs.model.ctx, d.roomID, name)
	if err != nil {
		return nil, err
	}
	return itemObject{roomID: d.roomID, slug: item.Slug}, nil
}

func (d itemsDirectory) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	world, err := fs.worldSession()
	if err != nil {
		return nil, err
	}
	items, err := world.ListItems(fs.model.ctx, d.roomID)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(items))
	for _, item := range items {
		entries = append(entries, filesystemEntry{name: item.Slug, object: itemObject{roomID: d.roomID, slug: item.Slug}})
	}
	return entries, nil
}

type itemObject struct {
	roomID int
	slug   string
}

func (itemObject) Commands() []command { return nil }

func (i itemObject) Display(fs virtualFilesystem) (string, error) {
	world, err := fs.worldSession()
	if err != nil {
		return "", err
	}
	item, err := world.GetItemBySlug(fs.model.ctx, i.roomID, i.slug)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s\n%s\n%s\nPlaced by %s.", item.Name, strings.Repeat("-", len([]rune(item.Name))), item.Description, item.Creator), nil
}

type boardsDirectory struct{}

func (boardsDirectory) Commands() []command { return nil }

// Display returns the board listing in the same tabular format used by the
// former board-list command.
func (boardsDirectory) Display(fs virtualFilesystem) (string, error) {
	forum, err := fs.boardSession()
	if err != nil {
		return "", err
	}
	boards, err := forum.ListBoards(fs.model.ctx)
	if err != nil {
		return "", err
	}
	if len(boards) == 0 {
		return "No boards have been created.", nil
	}

	var content strings.Builder
	content.WriteString("SLUG                 BOARD                         STATUS\n")
	for _, board := range boards {
		fmt.Fprintf(&content, "%-20s %-29s %s\n", board.Slug, board.Name, board.Status)
		if board.Description != "" {
			fmt.Fprintf(&content, "  %s\n", board.Description)
		}
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

func (boardsDirectory) Lookup(fs virtualFilesystem, name string) (filesystemObject, error) {
	forum, err := fs.boardSession()
	if err != nil {
		return nil, err
	}
	board, err := forum.GetBoardBySlug(fs.model.ctx, name)
	if err != nil {
		return nil, err
	}
	return boardObject{id: board.ID}, nil
}

func (boardsDirectory) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	forum, err := fs.boardSession()
	if err != nil {
		return nil, err
	}
	boards, err := forum.ListBoards(fs.model.ctx)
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

type boardObject struct {
	id int
}

func (boardObject) Commands() []command { return boardCommands() }

func (l boardObject) Permissions(fs virtualFilesystem) ([]service.PermissionSetting, error) {
	forum, err := fs.boardSession()
	if err != nil {
		return nil, err
	}
	return forum.BoardPermissions(fs.model.ctx, l.id)
}

func (l boardObject) SetPermission(fs virtualFilesystem, key string, base service.DefaultAudience, except []string) error {
	forum, err := fs.boardSession()
	if err != nil {
		return err
	}
	return forum.SetBoardPermission(fs.model.ctx, l.id, key, base, except)
}

func (l boardObject) Lookup(fs virtualFilesystem, name string) (filesystemObject, error) {
	forum, err := fs.boardSession()
	if err != nil {
		return nil, err
	}
	id, err := strconv.Atoi(name)
	if err != nil {
		return nil, errNoEnt
	}
	thread, err := forum.GetThreadByID(fs.model.ctx, id)
	if err != nil {
		return nil, err
	}
	if thread.BoardID != l.id {
		return nil, errNoEnt
	}
	return topicObject{id: id}, nil
}

func (l boardObject) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	forum, err := fs.boardSession()
	if err != nil {
		return nil, err
	}
	const pageSize = 100
	var entries []filesystemEntry
	for page := 1; ; page++ {
		threads, total, err := forum.ListThreadsPage(fs.model.ctx, l.id, page, pageSize)
		if err != nil {
			return nil, err
		}
		for _, thread := range threads {
			entries = append(entries, filesystemEntry{
				name:   strconv.Itoa(thread.ID),
				object: topicObject{id: thread.ID},
			})
		}
		if len(entries) >= total || len(threads) == 0 {
			break
		}
	}
	return entries, nil
}

// Display returns the board metadata followed by its topics. The directory
// entries remain independently available through ls and path navigation.
func (l boardObject) Display(fs virtualFilesystem) (string, error) {
	forum, err := fs.boardSession()
	if err != nil {
		return "", err
	}
	board, err := forum.GetBoardByID(fs.model.ctx, l.id)
	if err != nil {
		return "", err
	}

	var content strings.Builder
	if board.Description != "" {
		fmt.Fprintf(&content, "%s — %s\n", board.Name, board.Description)
	} else {
		fmt.Fprintf(&content, "%s\n", board.Name)
	}
	fmt.Fprintf(&content, "Board status: %s\n", board.Status)
	settings, err := l.Permissions(fs)
	if err != nil {
		return "", err
	}
	writePermissions(&content, settings)

	const pageSize = 100
	var threads []service.ThreadListing
	total := 0
	for page := 1; ; page++ {
		nextPage, pageTotal, err := forum.ListThreadsPage(fs.model.ctx, l.id, page, pageSize)
		if err != nil {
			return "", err
		}
		if pageTotal > total {
			total = pageTotal
		}
		threads = append(threads, nextPage...)
		if len(threads) >= total || len(nextPage) == 0 {
			break
		}
	}

	if len(threads) == 0 {
		content.WriteString("No topics found.")
		return strings.TrimRight(content.String(), "\n"), nil
	}

	content.WriteString("ID    TOPIC                                            REPLIES  LAST ACTIVITY\n")
	for _, thread := range threads {
		title := thread.Title
		if len(title) > 46 {
			title = title[:43] + "..."
		}
		fmt.Fprintf(&content, "%-4d  %-46s %7d  %s\n",
			thread.ID, title, thread.ReplyCount, relativeTime(thread.LastActivityAt))
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

type topicObject struct {
	id int
}

func (topicObject) Commands() []command { return threadCommands() }

func (l topicObject) Permissions(fs virtualFilesystem) ([]service.PermissionSetting, error) {
	forum, err := fs.boardSession()
	if err != nil {
		return nil, err
	}
	return forum.TopicPermissions(fs.model.ctx, l.id)
}

func (l topicObject) SetPermission(fs virtualFilesystem, key string, base service.DefaultAudience, except []string) error {
	forum, err := fs.boardSession()
	if err != nil {
		return err
	}
	return forum.SetTopicPermission(fs.model.ctx, l.id, key, base, except)
}

// Display returns the topic's opening post and all replies. Replies are read in
// bounded pages so a topic's displayed content is not silently truncated.
func (l topicObject) Display(fs virtualFilesystem) (string, error) {
	forum, err := fs.boardSession()
	if err != nil {
		return "", err
	}
	thread, err := forum.GetThreadByID(fs.model.ctx, l.id)
	if err != nil {
		return "", err
	}

	const pageSize = 100
	comments, total, err := forum.ListCommentsPage(fs.model.ctx, l.id, 1, pageSize)
	if err != nil {
		return "", err
	}
	for page := 2; len(comments) < total; page++ {
		nextPage, updatedTotal, err := forum.ListCommentsPage(fs.model.ctx, l.id, page, pageSize)
		if err != nil {
			return "", err
		}
		if updatedTotal > total {
			total = updatedTotal
		}
		if len(nextPage) == 0 {
			break
		}
		comments = append(comments, nextPage...)
	}

	var content strings.Builder
	separator := strings.Repeat("-", 72)
	fmt.Fprintf(&content, "[%d] %s\n", thread.ID, thread.Title)
	fmt.Fprintf(&content, "Started by %s · %s · %d replies\n",
		thread.Author.Username, thread.CreatedAt.Format("2006-01-02 15:04"), total)
	settings, err := l.Permissions(fs)
	if err != nil {
		return "", err
	}
	writePermissions(&content, settings)
	fmt.Fprintf(&content, "%s\n", separator)
	fmt.Fprintf(&content, "%s:\n", thread.Author.Username)
	fmt.Fprintf(&content, "%s\n", thread.Body)
	fmt.Fprintf(&content, "%s\n", separator)
	for _, comment := range comments {
		fmt.Fprintf(&content, "%s · %s\n",
			comment.Author.Username, comment.PostedAt.Format("2006-01-02 15:04"))
		fmt.Fprintf(&content, "%s\n", comment.Body)
		fmt.Fprintf(&content, "%s\n", separator)
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

// messagesDirectory holds a member's conversations, named by the viewer's own
// display IDs. In your own directory it lists every conversation you have; in
// someone else's it lists only the ones you share with them, so nothing about
// their other conversations is revealed.
type messagesDirectory struct {
	owner string
}

func (messagesDirectory) Commands() []command { return messagesDirectoryCommands() }

func (d messagesDirectory) isOwnedByViewer(fs virtualFilesystem) bool {
	return strings.EqualFold(d.owner, fs.model.user.Username)
}

func (d messagesDirectory) listings(fs virtualFilesystem) ([]service.ConversationListing, error) {
	conversations, err := fs.conversationSession()
	if err != nil {
		return nil, err
	}
	if d.isOwnedByViewer(fs) {
		return conversations.ListConversations(fs.model.ctx)
	}
	return conversations.ListConversationsWith(fs.model.ctx, d.owner)
}

// Display lists the conversations as a table, most recently active first.
func (d messagesDirectory) Display(fs virtualFilesystem) (string, error) {
	listings, err := d.listings(fs)
	if err != nil {
		return "", err
	}
	if len(listings) == 0 {
		return "No conversations.", nil
	}
	var content strings.Builder
	content.WriteString("ID   WITH            MESSAGES  LAST ACTIVITY     SUBJECT\n")
	for _, listing := range listings {
		fmt.Fprintf(&content, "%-4d %-15s %-9d %-17s %s\n",
			listing.DisplayID, listing.OtherUsername, listing.MessageCount,
			listing.LastActivityAt.Format("2006-01-02 15:04"), listing.Subject)
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

func (d messagesDirectory) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	listings, err := d.listings(fs)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(listings))
	for _, listing := range listings {
		entries = append(entries, filesystemEntry{
			name:   strconv.Itoa(listing.DisplayID),
			object: conversationObject{displayID: listing.DisplayID},
		})
	}
	return entries, nil
}

func (d messagesDirectory) Lookup(fs virtualFilesystem, name string) (filesystemObject, error) {
	displayID, err := strconv.Atoi(name)
	if err != nil || displayID < 1 {
		return nil, errNoEnt
	}
	// In your own directory any conversation you are a member of exists. In
	// someone else's, it must also be one you share with them.
	if d.isOwnedByViewer(fs) {
		conversations, err := fs.conversationSession()
		if err != nil {
			return nil, err
		}
		if _, err := conversations.GetConversation(fs.model.ctx, displayID); err != nil {
			return nil, err
		}
		return conversationObject{displayID: displayID}, nil
	}
	listings, err := d.listings(fs)
	if err != nil {
		return nil, err
	}
	for _, listing := range listings {
		if listing.DisplayID == displayID {
			return conversationObject{displayID: displayID}, nil
		}
	}
	return nil, errNoEnt
}

// conversationObject is one conversation, identified by the viewer's display ID.
type conversationObject struct {
	displayID int
}

func (conversationObject) Commands() []command { return conversationCommands() }

// Display returns the subject and every message. Messages are read in bounded
// pages so the displayed content is not silently truncated.
func (c conversationObject) Display(fs virtualFilesystem) (string, error) {
	conversations, err := fs.conversationSession()
	if err != nil {
		return "", err
	}
	conversation, err := conversations.GetConversation(fs.model.ctx, c.displayID)
	if err != nil {
		return "", err
	}

	const pageSize = 100
	messages, total, err := conversations.ListMessages(fs.model.ctx, c.displayID, 1, pageSize)
	if err != nil {
		return "", err
	}
	for page := 2; len(messages) < total; page++ {
		nextPage, updatedTotal, err := conversations.ListMessages(fs.model.ctx, c.displayID, page, pageSize)
		if err != nil {
			return "", err
		}
		if updatedTotal > total {
			total = updatedTotal
		}
		if len(nextPage) == 0 {
			break
		}
		messages = append(messages, nextPage...)
	}

	var content strings.Builder
	separator := strings.Repeat("-", 72)
	fmt.Fprintf(&content, "[%d] %s\n", conversation.DisplayID, conversation.Subject)
	fmt.Fprintf(&content, "Started by %s · %s · %d messages\n",
		conversation.StartedBy.Username, conversation.CreatedAt.Format("2006-01-02 15:04"), total)
	fmt.Fprintf(&content, "%s\n", separator)
	for _, message := range messages {
		fmt.Fprintf(&content, "%s · %s\n", message.Author.Username, message.PostedAt.Format("2006-01-02 15:04"))
		fmt.Fprintf(&content, "%s\n", message.Body)
		fmt.Fprintf(&content, "%s\n", separator)
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

// Resolve interprets paths by traversing directory-provided lookups. Relative
// paths are anchored at the supplied path node; absolute paths start at root.

func (m *sessionModel) currentLocation() *pathNode {
	if m.location == nil {
		return m.filesystem().Root()
	}
	return m.location
}

func (m *sessionModel) currentBoard() (boardObject, bool) {
	if m.currentLocation().object == nil {
		return boardObject{}, false
	}
	loc, ok := m.currentLocation().object.(boardObject)
	return loc, ok
}

func (m *sessionModel) currentTopic() (topicObject, bool) {
	if m.currentLocation().object == nil {
		return topicObject{}, false
	}
	loc, ok := m.currentLocation().object.(topicObject)
	return loc, ok
}

func (m *sessionModel) filesystem() virtualFilesystem {
	if m.filesystemRoot == nil {
		m.filesystemRoot = &pathNode{object: rootDirectory{currentUsername: m.user.Username}}
	}
	return virtualFilesystem{model: m, root: m.filesystemRoot}
}

func (fs virtualFilesystem) Root() *pathNode {
	if fs.root != nil {
		return fs.root
	}

	var username string
	if fs.model != nil {
		username = fs.model.user.Username
	}

	return &pathNode{object: rootDirectory{currentUsername: username}}
}

func (fs virtualFilesystem) Resolve(base *pathNode, target string) (*pathNode, error) {
	if target == "" {
		return base, nil
	}
	if base == nil {
		base = fs.Root()
	}

	current := base
	if path.IsAbs(target) {
		current = fs.Root()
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
			if !isDirectory(current.object) {
				return nil, fmt.Errorf("%s: %w", current.Path(), errNotDir)
			}
			object, err := lookupChild(fs, current.object, component)
			if isNotFound(err) {
				return nil, fmt.Errorf("%s: %w", path.Join(current.Path(), component), errNoEnt)
			}
			if err != nil {
				return nil, err
			}
			if gate, ok := object.(enterable); ok {
				if err := gate.CanEnter(fs); err != nil {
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

func (fs virtualFilesystem) Children(parent *pathNode) ([]*pathNode, error) {
	if !isDirectory(parent.object) {
		return nil, fmt.Errorf("%s: %w", parent.Path(), errNotDir)
	}
	entries, err := childEntries(fs, parent.object)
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

// isDirectory reports whether object can be navigated into, i.e. it implements
// either directory or staticDirectory.
func isDirectory(object filesystemObject) bool {
	switch object.(type) {
	case directory, staticDirectory:
		return true
	default:
		return false
	}
}
