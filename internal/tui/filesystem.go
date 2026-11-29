package tui

import (
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/service"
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
	// under it, or an error (such as "no such entry") when there is none. It runs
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
type displayable interface {
	filesystemObject
	// Display returns the content "show" prints for this object. Reload mutable
	// data from the service when it may have changed rather than trusting a
	// snapshot captured when the object was created, so "show" never reports
	// stale state. An empty string means there is nothing to show.
	Display(virtualFilesystem) (string, error)
}

// inheritedCommandProvider is an optional interface for a directory whose
// commands should stay available throughout its subtree, not only while it is
// the current location — for example the world "room" commands remain usable
// inside a room's items/ and doors/ directories.
type inheritedCommandProvider interface {
	// InheritedCommands returns the commands propagated to every descendant
	// location. It does not affect the commands each child owns via Commands.
	InheritedCommands() []command
}

var (
	_ staticDirectory = (*rootDirectory)(nil)

	_ staticDirectory = (*worldDirectory)(nil)
	_ displayable     = (*worldDirectory)(nil)

	_ directory   = (*roomsDirectory)(nil)
	_ displayable = (*roomsDirectory)(nil)

	_ staticDirectory          = (*roomObject)(nil)
	_ displayable              = (*roomObject)(nil)
	_ inheritedCommandProvider = (*roomObject)(nil)

	_ directory   = (*itemsDirectory)(nil)
	_ directory   = (*doorsDirectory)(nil)
	_ displayable = (*itemObject)(nil)
	_ displayable = (*doorObject)(nil)

	_ directory   = (*boardsDirectory)(nil)
	_ displayable = (*boardsDirectory)(nil)

	_ directory   = (*boardObject)(nil)
	_ displayable = (*boardObject)(nil)

	_ displayable = (*topicObject)(nil)

	_ directory = (*usersDirectory)(nil)

	_ displayable = (*userObject)(nil)
)

type usersDirectory struct{}

func (d usersDirectory) Commands() []command { return nil }

func (d usersDirectory) Lookup(fs virtualFilesystem, name string) (filesystemObject, error) {
	if fs.model == nil || fs.model.users == nil {
		return nil, fmt.Errorf("account service is unavailable")
	}
	profile, err := fs.model.users.GetUserProfileByUsername(fs.model.ctx, name)
	if err != nil {
		return nil, err
	}
	return userObject{profile: profile}, nil
}

func (d usersDirectory) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	if fs.model == nil || fs.model.users == nil {
		return nil, fmt.Errorf("account service is unavailable")
	}
	profiles, err := fs.model.users.ListUserProfiles(fs.model.ctx)
	if err != nil {
		return nil, err
	}

	entries := make([]filesystemEntry, 0, len(profiles))
	for _, profile := range profiles {
		entries = append(entries, filesystemEntry{
			name:   profile.Username,
			object: userObject{profile: profile},
		})
	}
	return entries, nil
}

type userObject struct {
	profile service.UserProfile
}

func (u userObject) Commands() []command { return nil }

func (u userObject) Display(_ virtualFilesystem) (string, error) {
	var content strings.Builder
	fmt.Fprintf(&content, "Username: %s\n", u.profile.Username)
	if u.profile.DisplayName != "" {
		fmt.Fprintf(&content, "Display name: %s\n", u.profile.DisplayName)
	}
	fmt.Fprintf(&content, "Role: %s\n", u.profile.Role)
	fmt.Fprintf(&content, "Joined: %s", u.profile.JoinedAt.Format(time.DateTime))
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
		return nil, fmt.Errorf("no such entry: %s", name)
	default:
		return nil, fmt.Errorf("not a directory")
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
		return nil, fmt.Errorf("not a directory")
	}
}

type rootDirectory struct{}

func (rootDirectory) Commands() []command { return nil }

func (rootDirectory) Children() []filesystemEntry {
	return []filesystemEntry{
		{name: "boards", object: boardsDirectory{}},
		{name: "users", object: usersDirectory{}},
		{name: "world", object: worldDirectory{}},
	}
}

type worldDirectory struct{}

func (worldDirectory) Commands() []command { return worldCommands() }

func (worldDirectory) Children() []filesystemEntry {
	return []filesystemEntry{{name: "rooms", object: roomsDirectory{}}}
}

func (d worldDirectory) Display(fs virtualFilesystem) (string, error) {
	return (roomsDirectory{}).Display(fs)
}

type roomsDirectory struct{}

func (roomsDirectory) Commands() []command { return nil }

func (roomsDirectory) Lookup(fs virtualFilesystem, name string) (filesystemObject, error) {
	if fs.model == nil || fs.model.world == nil {
		return nil, fmt.Errorf("world service is unavailable")
	}
	room, err := fs.model.world.GetRoomBySlug(fs.model.ctx, name)
	if err != nil {
		return nil, err
	}
	return roomObject{room: room}, nil
}

func (roomsDirectory) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	if fs.model == nil || fs.model.world == nil {
		return nil, fmt.Errorf("world service is unavailable")
	}
	rooms, err := fs.model.world.ListRooms(fs.model.ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(rooms))
	for _, room := range rooms {
		entries = append(entries, filesystemEntry{name: room.Slug, object: roomObject{room: room}})
	}
	return entries, nil
}

func (roomsDirectory) Display(fs virtualFilesystem) (string, error) {
	if fs.model == nil || fs.model.world == nil {
		return "", fmt.Errorf("world service is unavailable")
	}
	rooms, err := fs.model.world.ListRooms(fs.model.ctx)
	if err != nil {
		return "", err
	}
	if len(rooms) == 0 {
		return "The world is empty. Use 'create-room' here to create the first room.", nil
	}
	var content strings.Builder
	content.WriteString("ROOM                 OWNER                DESCRIPTION\n")
	for _, room := range rooms {
		description := room.Description
		if len([]rune(description)) > 48 {
			description = string([]rune(description)[:45]) + "..."
		}
		fmt.Fprintf(&content, "%-20s %-20s %s\n", room.Slug, room.Owner, description)
	}
	return strings.TrimRight(content.String(), "\n"), nil
}

type roomObject struct {
	room service.WorldRoom
}

func (roomObject) Commands() []command { return roomCommands() }

func (roomObject) InheritedCommands() []command { return roomCommands() }

func (r roomObject) Children() []filesystemEntry {
	return []filesystemEntry{
		{name: "doors", object: doorsDirectory{room: r.room}},
		{name: "items", object: itemsDirectory{room: r.room}},
	}
}

func (r roomObject) Display(fs virtualFilesystem) (string, error) {
	if fs.model == nil || fs.model.world == nil {
		return "", fmt.Errorf("world service is unavailable")
	}
	// Path nodes cache room objects, so reload mutable metadata before display.
	room, err := fs.model.world.GetRoomBySlug(fs.model.ctx, r.room.Slug)
	if err != nil {
		return "", err
	}
	r.room = room
	items, err := fs.model.world.ListItems(fs.model.ctx, r.room.ID)
	if err != nil {
		return "", err
	}
	doors, err := fs.model.world.ListDoors(fs.model.ctx, r.room.ID)
	if err != nil {
		return "", err
	}
	occupants, err := fs.model.world.Occupants(fs.model.ctx, r.room.ID)
	if err != nil {
		return "", err
	}

	var content strings.Builder
	fmt.Fprintf(&content, "%s\n%s\n", r.room.Name, strings.Repeat("-", len([]rune(r.room.Name))))
	if r.room.Description != "" {
		content.WriteString(r.room.Description + "\n")
	}
	content.WriteString("\nItems:\n")
	if len(items) == 0 {
		content.WriteString("  (none)\n")
	} else {
		for _, item := range items {
			fmt.Fprintf(&content, "  %s\n", item.Name)
		}
	}
	content.WriteString("Doors:\n")
	if len(doors) == 0 {
		content.WriteString("  (none)\n")
	} else {
		for _, door := range doors {
			fmt.Fprintf(&content, "  %s -> %s\n", door.Name, door.TargetRoomName)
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
	fmt.Fprintf(&content, "\nOwner: %s", r.room.Owner)
	return strings.TrimRight(content.String(), "\n"), nil
}

type itemsDirectory struct {
	room service.WorldRoom
}

func (itemsDirectory) Commands() []command { return nil }

func (d itemsDirectory) Lookup(fs virtualFilesystem, name string) (filesystemObject, error) {
	if fs.model == nil || fs.model.world == nil {
		return nil, fmt.Errorf("world service is unavailable")
	}
	item, err := fs.model.world.GetItemBySlug(fs.model.ctx, d.room.ID, name)
	if err != nil {
		return nil, err
	}
	return itemObject{item: item}, nil
}

func (d itemsDirectory) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	if fs.model == nil || fs.model.world == nil {
		return nil, fmt.Errorf("world service is unavailable")
	}
	items, err := fs.model.world.ListItems(fs.model.ctx, d.room.ID)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(items))
	for _, item := range items {
		entries = append(entries, filesystemEntry{name: item.Slug, object: itemObject{item: item}})
	}
	return entries, nil
}

type itemObject struct {
	item service.WorldItem
}

func (itemObject) Commands() []command { return nil }

func (i itemObject) Display(_ virtualFilesystem) (string, error) {
	return fmt.Sprintf("%s\n%s\n%s\nPlaced by %s.", i.item.Name, strings.Repeat("-", len([]rune(i.item.Name))), i.item.Description, i.item.Creator), nil
}

type doorsDirectory struct {
	room service.WorldRoom
}

func (doorsDirectory) Commands() []command { return nil }

func (d doorsDirectory) Lookup(fs virtualFilesystem, name string) (filesystemObject, error) {
	if fs.model == nil || fs.model.world == nil {
		return nil, fmt.Errorf("world service is unavailable")
	}
	door, err := fs.model.world.GetDoorBySlug(fs.model.ctx, d.room.ID, name)
	if err != nil {
		return nil, err
	}
	return doorObject{door: door}, nil
}

func (d doorsDirectory) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	if fs.model == nil || fs.model.world == nil {
		return nil, fmt.Errorf("world service is unavailable")
	}
	doors, err := fs.model.world.ListDoors(fs.model.ctx, d.room.ID)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(doors))
	for _, door := range doors {
		entries = append(entries, filesystemEntry{name: door.Slug, object: doorObject{door: door}})
	}
	return entries, nil
}

type doorObject struct {
	door service.WorldDoor
}

func (doorObject) Commands() []command { return nil }

func (d doorObject) Display(_ virtualFilesystem) (string, error) {
	return fmt.Sprintf("%s\nLeads to %s (/world/rooms/%s).", d.door.Name, d.door.TargetRoomName, d.door.TargetRoomSlug), nil
}

type boardsDirectory struct{}

func (boardsDirectory) Commands() []command { return nil }

// Display returns the board listing in the same tabular format used by the
// former board-list command.
func (boardsDirectory) Display(fs virtualFilesystem) (string, error) {
	if fs.model == nil || fs.model.boards == nil {
		return "", fmt.Errorf("forum service is unavailable")
	}
	boards, err := fs.model.boards.ListBoards(fs.model.ctx)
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
	board, err := fs.model.boards.GetBoardBySlug(fs.model.ctx, name)
	if err != nil {
		return nil, err
	}
	return boardObject{board: board}, nil
}

func (boardsDirectory) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	boards, err := fs.model.boards.ListBoards(fs.model.ctx)
	if err != nil {
		return nil, err
	}
	entries := make([]filesystemEntry, 0, len(boards))
	for _, board := range boards {
		entries = append(entries, filesystemEntry{
			name: board.Slug,
			object: boardObject{board: service.Board{
				ID: board.ID, Slug: board.Slug, Name: board.Name,
				Description: board.Description, Status: board.Status,
			}},
		})
	}
	return entries, nil
}

type boardObject struct {
	board service.Board
}

func (boardObject) Commands() []command { return boardCommands() }

func (l boardObject) Lookup(fs virtualFilesystem, name string) (filesystemObject, error) {
	id, err := strconv.Atoi(name)
	if err != nil {
		return nil, service.ErrThreadNotFound
	}
	thread, err := fs.model.boards.GetThreadByID(fs.model.ctx, id)
	if err != nil {
		return nil, err
	}
	if thread.BoardID != l.board.ID {
		return nil, service.ErrThreadNotFound
	}
	return topicObject{id: id}, nil
}

func (l boardObject) ReadDir(fs virtualFilesystem) ([]filesystemEntry, error) {
	const pageSize = 100
	var entries []filesystemEntry
	for page := 1; ; page++ {
		threads, total, err := fs.model.boards.ListThreadsPage(fs.model.ctx, l.board.ID, page, pageSize)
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
	if fs.model == nil || fs.model.boards == nil {
		return "", fmt.Errorf("forum service is unavailable")
	}

	var content strings.Builder
	if l.board.Description != "" {
		fmt.Fprintf(&content, "%s — %s\n", l.board.Name, l.board.Description)
	} else {
		content.WriteString(l.board.Name + "\n")
	}
	fmt.Fprintf(&content, "Board status: %s\n", l.board.Status)

	const pageSize = 100
	var threads []service.ThreadListing
	total := 0
	for page := 1; ; page++ {
		nextPage, pageTotal, err := fs.model.boards.ListThreadsPage(fs.model.ctx, l.board.ID, page, pageSize)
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

// Display returns the topic's opening post and all replies. Replies are read in
// bounded pages so a topic's displayed content is not silently truncated.
func (l topicObject) Display(fs virtualFilesystem) (string, error) {
	if fs.model == nil || fs.model.boards == nil {
		return "", fmt.Errorf("forum service is unavailable")
	}
	thread, err := fs.model.boards.GetThreadByID(fs.model.ctx, l.id)
	if err != nil {
		return "", err
	}

	const pageSize = 100
	comments, total, err := fs.model.boards.ListCommentsPage(fs.model.ctx, l.id, 1, pageSize)
	if err != nil {
		return "", err
	}
	for page := 2; len(comments) < total; page++ {
		nextPage, updatedTotal, err := fs.model.boards.ListCommentsPage(fs.model.ctx, l.id, page, pageSize)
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
	fmt.Fprintf(&content, "[%d] %s\n", thread.ID, thread.Title)
	fmt.Fprintf(&content, "Started by %s · %s · %d replies\n",
		thread.Author.Username, thread.CreatedAt.Format("2006-01-02 15:04"), total)
	content.WriteString(strings.Repeat("-", 72) + "\n")
	content.WriteString(thread.Author.Username + ":\n")
	content.WriteString(thread.Body + "\n")
	content.WriteString(strings.Repeat("-", 72) + "\n")
	for _, comment := range comments {
		fmt.Fprintf(&content, "%s · %s\n",
			comment.Author.Username, comment.PostedAt.Format("2006-01-02 15:04"))
		content.WriteString(comment.Body + "\n")
		content.WriteString(strings.Repeat("-", 72) + "\n")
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
		m.filesystemRoot = &pathNode{object: rootDirectory{}}
	}
	return virtualFilesystem{model: m, root: m.filesystemRoot}
}

func (fs virtualFilesystem) Root() *pathNode {
	if fs.root != nil {
		return fs.root
	}
	return &pathNode{object: rootDirectory{}}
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
				return nil, fmt.Errorf("%s is not a directory", current.Path())
			}
			object, err := lookupChild(fs, current.object, component)
			if err != nil {
				return nil, err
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
		return nil, fmt.Errorf("%s is not a directory", parent.Path())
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

// Paths returns path completions for all currently enumerable locations.

func (fs virtualFilesystem) Paths() []string {
	root := fs.Root()
	paths := []string{root.Path()}
	var walk func(*pathNode)
	walk = func(parent *pathNode) {
		children, err := fs.Children(parent)
		if err != nil {
			return
		}
		for _, child := range children {
			childPath := child.Path()
			if isDirectory(child.object) {
				// Root collections are useful without a trailing slash;
				// nested directories use one to distinguish them from leaves.
				if parent.Path() == "/" {
					paths = append(paths, childPath)
				} else {
					paths = append(paths, childPath+"/")
				}
				walk(child)
				continue
			}
			paths = append(paths, childPath)
		}
	}
	walk(root)
	return paths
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
