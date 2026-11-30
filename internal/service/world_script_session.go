package service

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

// Script-related operations of a world session. Item scripts may be edited by
// the item's creator or the room's owner/admin; room scripts by the room's
// owner/admin. Reading a script's source is open to every member; reading its log
// (which can hold chat the script chose to record) needs the edit permission.

// scriptTarget is the object a script operation refers to.
type scriptTarget struct {
	user    User
	room    WorldRoom
	item    *WorldItem // nil for the room itself
	key     objectKey
	info    ScriptInfo // everything but the verbs, which later commits fill in
	canEdit bool
}

// scriptTarget resolves the object a script operation refers to and works out
// whether the actor may change it: an item's creator, the room's owner and
// administrators may; a room's script only its owner and administrators. It does
// not refuse anyone: each operation decides what it requires.
func (s *WorldSession) scriptTarget(ctx context.Context, roomID int, slug string, isRoom bool) (scriptTarget, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return scriptTarget{}, err
	}
	room, err := s.roomByID(ctx, roomID)
	if err != nil {
		return scriptTarget{}, err
	}
	ownerOrAdmin := requireRoomOwnerOrAdmin(user, room) == nil
	if isRoom {
		return scriptTarget{user: user, room: room, key: objectKey{WorldOwnerRoom, room.ID}, canEdit: ownerOrAdmin, info: ScriptInfo{
			Source: room.Script, Enabled: room.ScriptEnabled, DisabledReason: room.ScriptDisabledReason,
			Author: room.ScriptAuthor, AuthorID: room.ScriptAuthorID, UpdatedAt: room.ScriptUpdatedAt, CanEdit: ownerOrAdmin,
		}}, nil
	}
	item, err := s.store.GetWorldItemBySlug(ctx, roomID, Slugify(slug))
	if err != nil {
		return scriptTarget{}, err
	}
	canEdit := ownerOrAdmin || (item.CreatorID == user.ID && ValidateUserRole(user.Role) == nil)
	return scriptTarget{user: user, room: room, item: &item, key: objectKey{WorldOwnerItem, item.ID}, canEdit: canEdit, info: ScriptInfo{
		Source: item.Script, Enabled: item.ScriptEnabled, DisabledReason: item.ScriptDisabledReason,
		Author: item.ScriptAuthor, AuthorID: item.ScriptAuthorID, UpdatedAt: item.ScriptUpdatedAt, CanEdit: canEdit,
	}}, nil
}

// editableScriptTarget is scriptTarget for operations that change a script or read
// its log: it refuses anyone who may not edit it.
func (s *WorldSession) editableScriptTarget(ctx context.Context, roomID int, slug string, isRoom bool) (scriptTarget, error) {
	target, err := s.scriptTarget(ctx, roomID, slug, isRoom)
	if err != nil {
		return scriptTarget{}, err
	}
	if !target.canEdit {
		return scriptTarget{}, ErrPermissionDenied
	}
	return target, nil
}

func (s *WorldSession) setScript(ctx context.Context, roomID int, slug string, isRoom bool, source string, enabled bool) error {
	if enabled && s.runtime.scriptingOff() {
		return ErrScriptingDisabled // switching a script off is still fine
	}
	target, err := s.editableScriptTarget(ctx, roomID, slug, isRoom)
	if err != nil {
		return err
	}
	if len(source) > WorldScriptMaxLength {
		return ErrScriptTooLong
	}
	var verbs []string
	if enabled && strings.TrimSpace(source) != "" {
		if !isRoom {
			if err := s.checkScriptCaps(ctx, *target.item); err != nil {
				return err
			}
		}
		var err error
		if verbs, err = s.runtime.CheckSource(ctx, source); err != nil {
			return err
		}
	}
	write := ScriptWrite{Source: source, Enabled: enabled, AuthorID: target.user.ID, Verbs: verbs}
	if !enabled {
		write.Reason = "disabled by " + target.user.Username
	}
	if isRoom {
		err = s.store.SetWorldRoomScript(ctx, roomID, write)
	} else {
		err = s.store.SetWorldItemScript(ctx, roomID, target.item.Slug, write)
	}
	if err != nil {
		return err
	}
	s.runtime.Reload(roomID)
	return nil
}

// checkScriptCaps enforces the limits on enabled scripted items, per room and
// per creating member, for an item that is about to have a script enabled. The
// item itself does not count against its own limit. The check is best effort: a
// concurrent save by the same member could slip one item past a cap.
func (s *WorldSession) checkScriptCaps(ctx context.Context, item WorldItem) error {
	cfg := s.runtime.cfg
	inRoom, err := s.store.CountEnabledWorldItemScripts(ctx, item.RoomID, item.ID)
	if err != nil {
		return err
	}
	if inRoom >= cfg.MaxScriptedItemsPerRoom {
		return fmt.Errorf("%w: this room already has the maximum of %d; disable or remove one first", ErrTooManyScripts, cfg.MaxScriptedItemsPerRoom)
	}
	byCreator, err := s.store.CountEnabledWorldItemScriptsByCreator(ctx, item.CreatorID, item.ID)
	if err != nil {
		return err
	}
	if byCreator >= cfg.MaxScriptedItemsPerMember {
		return fmt.Errorf("%w: its creator (%s) already has the maximum of %d scripted items across all rooms; disable or remove one first",
			ErrTooManyScripts, item.Creator, cfg.MaxScriptedItemsPerMember)
	}
	return nil
}

func (s *WorldSession) SetItemScript(ctx context.Context, roomID int, slug, source string, enabled bool) error {
	return s.setScript(ctx, roomID, slug, false, source, enabled)
}

func (s *WorldSession) SetRoomScript(ctx context.Context, roomID int, source string, enabled bool) error {
	return s.setScript(ctx, roomID, "", true, source, enabled)
}

// ItemScript describes an item's script, source included. Any member who can see
// the room may read it (a script can hear everything said in its room, so what
// it does is public); info.CanEdit says whether the caller may also change it.
func (s *WorldSession) ItemScript(ctx context.Context, roomID int, slug string) (ScriptInfo, error) {
	target, err := s.scriptTarget(ctx, roomID, slug, false)
	if err != nil {
		return ScriptInfo{}, err
	}
	info := target.info
	if info.Verbs, err = s.itemVerbs(ctx, roomID, *target.item); err != nil {
		return ScriptInfo{}, err
	}
	return info, nil
}

// RoomScript is ItemScript for the room's own script.
func (s *WorldSession) RoomScript(ctx context.Context, roomID int) (ScriptInfo, error) {
	target, err := s.scriptTarget(ctx, roomID, "", true)
	if err != nil {
		return ScriptInfo{}, err
	}
	return target.info, nil
}

func (s *WorldSession) ItemScriptLog(ctx context.Context, roomID int, slug string) ([]string, error) {
	target, err := s.editableScriptTarget(ctx, roomID, slug, false)
	if err != nil {
		return nil, err
	}
	return s.runtime.ScriptLog(target.key.kind, target.key.id), nil
}

func (s *WorldSession) RoomScriptLog(ctx context.Context, roomID int) ([]string, error) {
	target, err := s.editableScriptTarget(ctx, roomID, "", true)
	if err != nil {
		return nil, err
	}
	return s.runtime.ScriptLog(target.key.kind, target.key.id), nil
}

// ItemVerbs lists the custom verbs an item supports. Any member may ask.
func (s *WorldSession) ItemVerbs(ctx context.Context, roomID int, slug string) ([]string, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	if _, err := s.roomByID(ctx, roomID); err != nil {
		return nil, err
	}
	item, err := s.store.GetWorldItemBySlug(ctx, roomID, Slugify(slug))
	if err != nil {
		return nil, err
	}
	return s.itemVerbs(ctx, roomID, item)
}

// itemVerbs answers from the verb list stored when the script was saved, without
// involving the runtime. Only a script saved before verbs were recorded needs the
// runtime, once: loading it there stores the list.
//
// The stored list is what is advertised (verbs, look, examine) and what use
// validates against, so a script must declare its verbs at the top level
// (verbs = { name = function(ev) ... end }); verbs added later by a handler are
// not seen.
func (s *WorldSession) itemVerbs(ctx context.Context, roomID int, item WorldItem) ([]string, error) {
	if !item.ScriptEnabled || strings.TrimSpace(item.Script) == "" {
		return nil, nil
	}
	if item.VerbsKnown {
		return item.Verbs, nil
	}
	return s.runtime.ItemVerbs(ctx, item)
}

func validVerbText(text string, max int) bool {
	if text == "" || len([]rune(text)) > max {
		return false
	}
	for _, r := range text {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// UseItem invokes an item's verb on behalf of the member, who must be present.
// It is fire-and-forget, like ExamineItem: everything that can be checked cheaply
// is checked here, in the caller's goroutine (the actor, their presence, the item,
// that it has an enabled script, that the verb is valid and is one of the item's
// stored verbs), then the verb is queued for the run loop and nil returned. What
// the script says arrives as ordinary room events, and the problems only the loop
// can see (its owner's CPU budget is spent, the handler failed, the script has
// gone) arrive as a system line. ErrScriptBusy means the loop's inbox is full.
func (s *WorldSession) UseItem(ctx context.Context, roomID int, slug, verb string, args []string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	if !s.hub.HasSession(roomID, s.sessionID) {
		return ErrPermissionDenied
	}
	item, err := s.store.GetWorldItemBySlug(ctx, roomID, Slugify(slug))
	if err != nil {
		return err
	}
	if !validVerbText(verb, maxVerbLength) || len(args) > maxVerbArgs {
		return ErrVerbInvalid
	}
	for _, arg := range args {
		if len([]rune(arg)) > maxVerbArgLength || strings.IndexFunc(arg, unicode.IsControl) >= 0 {
			return ErrVerbInvalid
		}
	}
	if !item.ScriptEnabled || strings.TrimSpace(item.Script) == "" {
		return ErrItemNotScripted
	}
	if s.runtime.scriptingOff() {
		return ErrScriptingDisabled
	}
	// A script saved before verbs were recorded has no list yet: the loop checks
	// the verb against the live script instead.
	if item.VerbsKnown && !containsString(item.Verbs, verb) {
		return ErrVerbUnknown
	}
	return s.runtime.UseItem(roomID, item, user.Username, verb, args)
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// TakeScriptNotices returns the caller's unread script notices, oldest first, and
// marks them read: each is shown once.
func (s *WorldSession) TakeScriptNotices(ctx context.Context) ([]ScriptNotice, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.TakeWorldScriptNotices(ctx, user.ID)
}

// IgnoreItem stops the caller (every session of theirs, at once) from seeing
// what the item's script says. It works on any item the caller can see, scripted
// or not; ignoring twice is fine. Room scripts cannot be ignored.
func (s *WorldSession) IgnoreItem(ctx context.Context, roomID int, slug string) error {
	user, item, err := s.lookupItem(ctx, roomID, slug)
	if err != nil {
		return err
	}
	// Store and live list change together with respect to joins; see ignoreMu.
	s.hub.ignoreMu.Lock()
	defer s.hub.ignoreMu.Unlock()
	if err := s.store.AddWorldItemIgnore(ctx, user.ID, item.ID); err != nil {
		return err
	}
	s.hub.SetItemIgnored(user.ID, item.ID, true)
	return nil
}

// UnignoreItem undoes IgnoreItem and reports whether the item had been ignored.
// It is not an error if it was not: the result is false and nothing changes.
func (s *WorldSession) UnignoreItem(ctx context.Context, roomID int, slug string) (bool, error) {
	user, item, err := s.lookupItem(ctx, roomID, slug)
	if err != nil {
		return false, err
	}
	// Store and live list change together with respect to joins; see ignoreMu.
	s.hub.ignoreMu.Lock()
	defer s.hub.ignoreMu.Unlock()
	removed, err := s.store.RemoveWorldItemIgnore(ctx, user.ID, item.ID)
	if err != nil {
		return false, err
	}
	if removed {
		s.hub.SetItemIgnored(user.ID, item.ID, false)
	}
	return removed, nil
}

// IgnoredItems lists the items in the room that the caller ignores.
func (s *WorldSession) IgnoredItems(ctx context.Context, roomID int) ([]WorldItem, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.roomByID(ctx, roomID); err != nil {
		return nil, err
	}
	items, err := s.store.ListIgnoredWorldItems(ctx, user.ID, roomID)
	for i := range items {
		items[i].Script = "" // source is only available through ItemScript
	}
	return items, err
}
