package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

var (
	ErrScriptingSuspended   = errors.New("your scripting has been suspended by an administrator")
	ErrScriptTargetInvalid  = errors.New("a script target is a room (room-slug) or an item (room-slug/item-slug)")
	ErrScriptTargetNoScript = errors.New("that object has no script")
	ErrScriptNoAdmin        = errors.New("there is no administrator account to attribute this to")
)

// ScriptedObject is one room or item that has a script, as an administrator sees it.
type ScriptedObject struct {
	Kind           string // WorldOwnerRoom or WorldOwnerItem
	ID             int
	Path           string // "room-slug" or "room-slug/item-slug", the form targets are given in
	Name           string // the object's display name
	RoomName       string
	Owner          string // an item's creator, a room's owner
	OwnerID        int
	Author         string // last editor; "" if unknown
	AuthorID       int
	Enabled        bool
	SourceBytes    int
	UpdatedAt      time.Time
	DisabledReason string
	Policy         string // the script policy of the room it is in
}

// ScriptBan is a member whose scripting is suspended.
type ScriptBan struct {
	UserID    int
	Username  string
	BannedBy  string
	Reason    string
	CreatedAt time.Time
}

// ScriptAdminStore is what script administration needs from persistence. It is
// deliberately narrow: forumctl, a separate process that opens only the
// database, builds a ScriptAdmin over it, and so does the running server.
type ScriptAdminStore interface {
	GetWorldScriptControl(ctx context.Context) (enabled bool, epoch int64, err error)
	SetWorldScriptingEnabled(ctx context.Context, enabled bool) error
	BumpWorldScriptEpoch(ctx context.Context) (int64, error)

	GetUserByUsername(ctx context.Context, username string) (User, error)
	GetWorldRoomBySlug(ctx context.Context, slug string) (WorldRoom, error)
	GetWorldItemBySlug(ctx context.Context, roomID int, slug string) (WorldItem, error)
	// ListWorldScriptedObjects lists every room and item that has a script, by path.
	ListWorldScriptedObjects(ctx context.Context) ([]ScriptedObject, error)
	// ListEnabledWorldScriptsByAuthor lists the enabled scripts userID last edited.
	ListEnabledWorldScriptsByAuthor(ctx context.Context, userID int) ([]ScriptedObject, error)
	// ForceDisableWorldItemScript and ForceDisableWorldRoomScript switch a script
	// off whatever its source is (an administrator acts on what is stored now) and
	// report whether it had been on.
	ForceDisableWorldItemScript(ctx context.Context, itemID int, reason string) (changed bool, err error)
	ForceDisableWorldRoomScript(ctx context.Context, roomID int, reason string) (changed bool, err error)
	// AddWorldScriptBan suspends userID's scripting (updating the reason if they
	// already are). RemoveWorldScriptBan lifts it and reports whether there was one.
	AddWorldScriptBan(ctx context.Context, userID, bannedBy int, reason string) error
	RemoveWorldScriptBan(ctx context.Context, userID int) (bool, error)
	GetWorldScriptBan(ctx context.Context, userID int) (reason string, banned bool, err error)
	ListWorldScriptBans(ctx context.Context) ([]ScriptBan, error)
	AddWorldScriptNotice(ctx context.Context, userID int, text string) (int, error)
}

// IssuedNotice is a notice an administrative action stored. A caller that is a
// running server shows it at once to the member if they are connected.
type IssuedNotice struct {
	ID     int
	UserID int
	Text   string
}

// ScriptTarget is the parsed form of "room-slug" or "room-slug/item-slug".
type ScriptTarget struct {
	RoomSlug string
	ItemSlug string // "" for the room's own script
}

func (t ScriptTarget) String() string {
	if t.ItemSlug == "" {
		return t.RoomSlug
	}
	return t.RoomSlug + "/" + t.ItemSlug
}

// ParseScriptTarget parses the one spelling of a script target that forumctl and
// the in-app admin commands share: a room's slug, or a room's slug and an item's
// slug separated by a slash. Each part is slugified like every other lookup in the
// world, so "Workshop/Big Lamp" works; anything with an empty part or more than one
// slash is rejected.
func ParseScriptTarget(text string) (ScriptTarget, error) {
	parts := strings.Split(strings.TrimSpace(text), "/")
	if len(parts) > 2 {
		return ScriptTarget{}, ErrScriptTargetInvalid
	}
	var slugs []string
	for _, part := range parts {
		slug := Slugify(part)
		if slug == "" {
			return ScriptTarget{}, ErrScriptTargetInvalid
		}
		slugs = append(slugs, slug)
	}
	target := ScriptTarget{RoomSlug: slugs[0]}
	if len(slugs) == 2 {
		target.ItemSlug = slugs[1]
	}
	return target, nil
}

// ScriptingStatus is the server-wide scripting state.
type ScriptingStatus struct {
	Enabled bool
	// Epoch counts out-of-process changes to script state. A running server
	// reloads its loaded rooms whenever it sees it change.
	Epoch int64
}

// String is the one-line description both forumctl and the in-app admin commands print.
func (s ScriptingStatus) String() string {
	state := "on"
	if !s.Enabled {
		state = "off"
	}
	return fmt.Sprintf("Scripting is %s (control epoch %d).", state, s.Epoch)
}

// ScriptAdmin provides the administrator's scripting controls. Changes are made
// in the database; running servers pick them up through their control poll (once
// per tick), so nothing needs restarting. Authorization is the caller's job:
// forumctl runs with database access, and the TUI session methods check the
// admin capability before calling it.
type ScriptAdmin struct {
	store ScriptAdminStore
}

func NewScriptAdmin(store ScriptAdminStore) *ScriptAdmin { return &ScriptAdmin{store: store} }

// Status reads the switch and the epoch.
func (a *ScriptAdmin) Status(ctx context.Context) (ScriptingStatus, error) {
	enabled, epoch, err := a.store.GetWorldScriptControl(ctx)
	return ScriptingStatus{Enabled: enabled, Epoch: epoch}, err
}

// SetEnabled switches scripting on or off for the whole server and bumps the
// epoch, so that a server that sees only the epoch (a poll that happened between
// an off and an on) still reloads.
func (a *ScriptAdmin) SetEnabled(ctx context.Context, enabled bool) error {
	if err := a.store.SetWorldScriptingEnabled(ctx, enabled); err != nil {
		return err
	}
	_, err := a.store.BumpWorldScriptEpoch(ctx)
	return err
}

// List returns every scripted room and item, by path.
func (a *ScriptAdmin) List(ctx context.Context) ([]ScriptedObject, error) {
	objects, err := a.store.ListWorldScriptedObjects(ctx)
	sort.Slice(objects, func(i, j int) bool { return objects[i].Path < objects[j].Path })
	return objects, err
}

// resolve finds the scripted object a target names.
func (a *ScriptAdmin) resolve(ctx context.Context, text string) (ScriptedObject, error) {
	target, err := ParseScriptTarget(text)
	if err != nil {
		return ScriptedObject{}, err
	}
	room, err := a.store.GetWorldRoomBySlug(ctx, target.RoomSlug)
	if err != nil {
		return ScriptedObject{}, err // ErrRoomNotFound
	}
	if target.ItemSlug == "" {
		return ScriptedObject{Kind: WorldOwnerRoom, ID: room.ID, Path: room.Slug, Name: room.Name, RoomName: room.Name,
			OwnerID: room.OwnerID, AuthorID: room.ScriptAuthorID, Enabled: room.ScriptEnabled && room.Script != ""}, a.requireScript(room.Script)
	}
	item, err := a.store.GetWorldItemBySlug(ctx, room.ID, target.ItemSlug)
	if err != nil {
		return ScriptedObject{}, err // ErrItemNotFound
	}
	return ScriptedObject{Kind: WorldOwnerItem, ID: item.ID, Path: room.Slug + "/" + item.Slug, Name: item.Name, RoomName: room.Name,
		OwnerID: item.CreatorID, AuthorID: item.ScriptAuthorID, Enabled: item.ScriptEnabled && item.Script != ""}, a.requireScript(item.Script)
}

func (a *ScriptAdmin) requireScript(source string) error {
	if strings.TrimSpace(source) == "" {
		return ErrScriptTargetNoScript
	}
	return nil
}

// disableReason is what is stored with a script an administrator switched off.
func disableReason(prefix, reason string) string {
	if reason = strings.TrimSpace(reason); reason != "" {
		return prefix + ": " + reason
	}
	return prefix
}

// forceDisable switches obj off whatever source it holds now.
func (a *ScriptAdmin) forceDisable(ctx context.Context, obj ScriptedObject, reason string) (bool, error) {
	if obj.Kind == WorldOwnerRoom {
		return a.store.ForceDisableWorldRoomScript(ctx, obj.ID, reason)
	}
	return a.store.ForceDisableWorldItemScript(ctx, obj.ID, reason)
}

func (obj ScriptedObject) label() string {
	if obj.Kind == WorldOwnerRoom {
		return "the room " + obj.RoomName
	}
	return fmt.Sprintf("\"%s\" in %s", obj.Name, obj.RoomName)
}

// noticeRecipient is who an administrator's action on obj is told to: the script's
// last editor, else its owner.
func (obj ScriptedObject) noticeRecipient() int {
	if obj.AuthorID != 0 {
		return obj.AuthorID
	}
	return obj.OwnerID
}

// Disable switches off the script on target (a room or room/item path). The
// reason is stored with it ("disabled by an administrator: <reason>"), the author
// is sent a notice, and the epoch is bumped so that running servers stop it. It
// reports whether the script had been on, and the notices it stored (so a running
// server can show them to a connected member at once).
func (a *ScriptAdmin) Disable(ctx context.Context, target, reason string) (changed bool, notices []IssuedNotice, err error) {
	obj, err := a.resolve(ctx, target)
	if err != nil {
		return false, nil, err
	}
	changed, err = a.forceDisable(ctx, obj, disableReason("disabled by an administrator", reason))
	if err != nil || !changed {
		return false, nil, err
	}
	if to := obj.noticeRecipient(); to != 0 {
		text := fmt.Sprintf("Your script on %s was switched off by an administrator", obj.label())
		if reason = strings.TrimSpace(reason); reason != "" {
			text += ": " + reason
		}
		if id, err := a.store.AddWorldScriptNotice(ctx, to, text+"."); err == nil {
			notices = append(notices, IssuedNotice{ID: id, UserID: to, Text: text + "."})
		}
	}
	_, err = a.store.BumpWorldScriptEpoch(ctx)
	return true, notices, err
}

// Ban suspends username's scripting: they can no longer enable a script, and every
// script they last edited that is on is switched off ("scripting suspended by an
// administrator: <reason>"). They get one notice listing them, and the epoch is
// bumped. Banning someone already banned updates the reason and switches off
// anything they enabled since. bannedBy is the administrator's account. It returns
// the paths of the scripts it switched off and the notice stored.
func (a *ScriptAdmin) Ban(ctx context.Context, bannedBy int, username, reason string) (disabled []string, notices []IssuedNotice, err error) {
	user, err := a.store.GetUserByUsername(ctx, strings.TrimSpace(username))
	if err != nil {
		return nil, nil, err
	}
	reason = strings.TrimSpace(reason)
	// The ban first, so nothing can be enabled while the scripts are being switched off.
	if err := a.store.AddWorldScriptBan(ctx, user.ID, bannedBy, reason); err != nil {
		return nil, nil, err
	}
	objects, err := a.store.ListEnabledWorldScriptsByAuthor(ctx, user.ID)
	if err != nil {
		return nil, nil, err
	}
	why := disableReason("scripting suspended by an administrator", reason)
	for _, obj := range objects {
		changed, err := a.forceDisable(ctx, obj, why)
		if err != nil {
			return disabled, notices, err
		}
		if changed {
			disabled = append(disabled, obj.Path)
		}
	}
	text := "Your scripting was suspended by an administrator"
	if reason != "" {
		text += ": " + reason
	}
	text += "."
	if len(disabled) > 0 {
		text += " These scripts were switched off: " + strings.Join(disabled, ", ") + "."
	}
	if id, err := a.store.AddWorldScriptNotice(ctx, user.ID, text); err == nil {
		notices = append(notices, IssuedNotice{ID: id, UserID: user.ID, Text: text})
	}
	_, err = a.store.BumpWorldScriptEpoch(ctx)
	return disabled, notices, err
}

// Unban lifts a suspension and reports whether there was one. Scripts that were
// switched off stay off until their authors enable them again.
func (a *ScriptAdmin) Unban(ctx context.Context, username string) (bool, error) {
	user, err := a.store.GetUserByUsername(ctx, strings.TrimSpace(username))
	if err != nil {
		return false, err
	}
	return a.store.RemoveWorldScriptBan(ctx, user.ID)
}

// Bans lists the suspended members.
func (a *ScriptAdmin) Bans(ctx context.Context) ([]ScriptBan, error) {
	return a.store.ListWorldScriptBans(ctx)
}

// FormatScriptList renders objects as a table, one string per line (header
// first), the way forumctl and the in-app admin commands both print them.
func FormatScriptList(objects []ScriptedObject) []string {
	lines := []string{fmt.Sprintf("%-28s %-12s %-12s %-8s %6s  %-16s %s", "PATH", "OWNER", "EDITOR", "STATE", "BYTES", "EDITED", "NOTE")}
	for _, o := range objects {
		state, note := "on", ""
		if !o.Enabled {
			state, note = "off", o.DisabledReason
		}
		if o.Policy != "" && o.Policy != ScriptPolicyOpen {
			if note != "" {
				note += "; "
			}
			note += "room policy: " + ScriptPolicyLabel(o.Policy)
		}
		editor := o.Author
		if editor == "" {
			editor = "unknown"
		}
		edited := "unknown"
		if !o.UpdatedAt.IsZero() {
			edited = o.UpdatedAt.UTC().Format("2006-01-02 15:04")
		}
		lines = append(lines, fmt.Sprintf("%-28s %-12s %-12s %-8s %6d  %-16s %s", o.Path, o.Owner, editor, state, o.SourceBytes, edited, note))
	}
	return lines
}

// FormatScriptBans renders the suspended members, one string per line.
func FormatScriptBans(bans []ScriptBan) []string {
	lines := make([]string, 0, len(bans))
	for _, ban := range bans {
		line := fmt.Sprintf("%-16s by %-12s %s", ban.Username, ban.BannedBy, ban.CreatedAt.UTC().Format("2006-01-02"))
		if ban.Reason != "" {
			line += "  " + ban.Reason
		}
		lines = append(lines, line)
	}
	return lines
}
