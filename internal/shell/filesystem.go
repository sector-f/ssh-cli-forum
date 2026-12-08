package shell

import (
	"context"
	"errors"
	"fmt"
	"path"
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
