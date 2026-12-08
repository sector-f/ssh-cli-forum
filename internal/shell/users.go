package shell

import (
	"context"
	"fmt"
	"strings"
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
