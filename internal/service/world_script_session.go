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
	if enabled {
		// The room's policy decides whose scripts may be turned on in it.
		if why := scriptPolicyBlocks(target.room.ScriptPolicy, target.room.OwnerID, target.user.ID); why != "" {
			return fmt.Errorf("%w: %s", ErrScriptsRestricted, why)
		}
		// A suspended member cannot turn scripts on (they can still turn them off).
		reason, banned, err := s.store.GetWorldScriptBan(ctx, target.user.ID)
		if err != nil {
			return err
		}
		if banned {
			if reason != "" {
				return fmt.Errorf("%w: %s", ErrScriptingSuspended, reason)
			}
			return ErrScriptingSuspended
		}
	}
	var verbs []string
	if enabled && strings.TrimSpace(source) != "" {
		if !isRoom {
			if err := s.checkScriptCaps(ctx, target.room, *target.item); err != nil {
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
// item itself does not count against its own limit. The room's cap counts only
// the scripts the room's policy lets run, so ones it keeps quiet do not hold slots
// (see ScriptMayRun); the per-member cap does not depend on any policy. The check
// is best effort: a concurrent save by the same member could slip one item past a cap.
func (s *WorldSession) checkScriptCaps(ctx context.Context, room WorldRoom, item WorldItem) error {
	cfg := s.runtime.cfg
	inRoom, err := s.store.CountRunnableWorldItemScripts(ctx, room.ID, item.ID, room.ScriptPolicy, room.OwnerID)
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
	info.Verbs = s.itemVerbs(*target.item)
	return s.withPolicy(info, target), nil
}

// RoomScript is ItemScript for the room's own script.
func (s *WorldSession) RoomScript(ctx context.Context, roomID int) (ScriptInfo, error) {
	target, err := s.scriptTarget(ctx, roomID, "", true)
	if err != nil {
		return ScriptInfo{}, err
	}
	return s.withPolicy(target.info, target), nil
}

// withPolicy adds the room's script policy to info, and why an enabled script is
// not running: scripting being switched off server-wide, or the room's policy.
func (s *WorldSession) withPolicy(info ScriptInfo, target scriptTarget) ScriptInfo {
	info.RoomPolicy = target.room.ScriptPolicy
	if info.Enabled {
		if s.runtime.scriptingOff() {
			info.NotRunning = "scripting is switched off on this server"
		} else {
			info.NotRunning = scriptPolicyBlocks(target.room.ScriptPolicy, target.room.OwnerID, info.AuthorID)
		}
	}
	return info
}

// SetScriptPolicy sets what scripts the room runs: "open" (any member's, the
// default), "owner" (only scripts whose last editor is the room's owner) or "off"
// (none). Room owner or administrator only. The room's scripts are reloaded, so it
// applies at once; nothing stored about the scripts changes, so setting the policy
// back restores them.
func (s *WorldSession) SetScriptPolicy(ctx context.Context, roomID int, policy string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.roomByID(ctx, roomID)
	if err != nil {
		return err
	}
	if err := requireRoomOwnerOrAdmin(user, room); err != nil {
		return err
	}
	if !ValidScriptPolicy(policy) {
		return ErrScriptPolicyInvalid
	}
	if err := s.store.SetWorldRoomScriptPolicy(ctx, roomID, policy); err != nil {
		return err
	}
	s.runtime.Reload(roomID)
	return nil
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
	room, err := s.roomByID(ctx, roomID)
	if err != nil {
		return nil, err
	}
	item, err := s.store.GetWorldItemBySlug(ctx, roomID, Slugify(slug))
	if err != nil {
		return nil, err
	}
	if !s.scriptActive(room, item) {
		return nil, nil // a script that is not running offers nothing
	}
	return s.itemVerbs(item), nil
}

// scriptActive says whether item's script is on and actually runs: enabled, let
// run by room's policy, and scripting not switched off server-wide.
func (s *WorldSession) scriptActive(room WorldRoom, item WorldItem) bool {
	return item.ScriptEnabled && strings.TrimSpace(item.Script) != "" &&
		ScriptMayRun(room.ScriptPolicy, room.OwnerID, item.ScriptAuthorID) && !s.runtime.scriptingOff()
}

// itemVerbs answers from the verb list stored when the script was saved, without
// involving the runtime.
//
// The stored list is what is advertised (verbs, look, examine) and what use
// validates against, so a script must declare its verbs at the top level
// (verbs = { name = function(ev) ... end }); verbs added later by a handler are
// not seen.
func (s *WorldSession) itemVerbs(item WorldItem) []string {
	if !item.ScriptEnabled || strings.TrimSpace(item.Script) == "" {
		return nil
	}
	return item.Verbs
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
	room, err := s.roomByID(ctx, roomID)
	if err != nil {
		return err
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
	if !s.scriptActive(room, item) {
		return ErrItemNotScripted // the room's policy keeps its script quiet
	}
	if !containsString(item.Verbs, verb) {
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

// --- administration -----------------------------------------------------------

// requireScriptAdmin re-checks the admin capability: the TUI hides these
// commands from everyone else, but the service does not rely on that.
func (s *WorldSession) requireScriptAdmin(ctx context.Context) (User, *ScriptAdmin, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return User{}, nil, err
	}
	if !user.HasCapability(CapabilityAdmin) {
		return User{}, nil, ErrPermissionDenied
	}
	return user, NewScriptAdmin(s.store), nil
}

// afterAdminChange makes an administrator's action take effect at once in this
// process (the runtime would see the bumped epoch at its next tick anyway) and
// shows the notices it stored to any member who is connected.
func (s *WorldSession) afterAdminChange(ctx context.Context, notices []IssuedNotice) {
	for _, n := range notices {
		if s.hub.NotifyUser(n.UserID, n.Text) {
			_ = s.store.MarkWorldScriptNoticeRead(ctx, n.ID)
		}
	}
	s.runtime.Refresh()
}

// ScriptingStatus is the server-wide scripting state. Administrators only.
func (s *WorldSession) ScriptingStatus(ctx context.Context) (ScriptingStatus, error) {
	_, admin, err := s.requireScriptAdmin(ctx)
	if err != nil {
		return ScriptingStatus{}, err
	}
	status, err := admin.Status(ctx)
	if since, pollErr := s.runtime.controlHealth(); !since.IsZero() {
		status.ControlFailingSince, status.ControlError = since, pollErr.Error()
	}
	return status, err
}

// SetScriptingEnabled switches scripting on or off server-wide. Administrators only.
func (s *WorldSession) SetScriptingEnabled(ctx context.Context, enabled bool) error {
	_, admin, err := s.requireScriptAdmin(ctx)
	if err != nil {
		return err
	}
	err = admin.SetEnabled(ctx, enabled)
	s.afterAdminChange(ctx, nil) // the switch may be written even if the epoch bump failed
	return err
}

// ListScriptedObjects lists every scripted room and item. Administrators only.
func (s *WorldSession) ListScriptedObjects(ctx context.Context) ([]ScriptedObject, error) {
	_, admin, err := s.requireScriptAdmin(ctx)
	if err != nil {
		return nil, err
	}
	return admin.List(ctx)
}

// DisableScript switches off the script on target (a room, or room/item). It
// reports whether it had been on, and does so even alongside an error (the script
// is off but a later step failed). Administrators only.
func (s *WorldSession) DisableScript(ctx context.Context, target, reason string) (bool, error) {
	_, admin, err := s.requireScriptAdmin(ctx)
	if err != nil {
		return false, err
	}
	changed, notices, err := admin.Disable(ctx, target, reason)
	s.afterAdminChange(ctx, notices) // the script may be off even if a later step failed
	return changed, err
}

// BanScripter suspends a member's scripting and switches off the scripts they
// last edited, returning their paths. Administrators only.
func (s *WorldSession) BanScripter(ctx context.Context, username, reason string) ([]string, error) {
	user, admin, err := s.requireScriptAdmin(ctx)
	if err != nil {
		return nil, err
	}
	disabled, notices, err := admin.Ban(ctx, user.ID, username, reason)
	s.afterAdminChange(ctx, notices) // whatever was done before an error still applies
	return disabled, err
}

// UnbanScripter lifts a suspension and reports whether there was one.
// Administrators only.
func (s *WorldSession) UnbanScripter(ctx context.Context, username string) (bool, error) {
	_, admin, err := s.requireScriptAdmin(ctx)
	if err != nil {
		return false, err
	}
	return admin.Unban(ctx, username)
}

// ScriptBans lists the suspended members. Administrators only.
func (s *WorldSession) ScriptBans(ctx context.Context) ([]ScriptBan, error) {
	_, admin, err := s.requireScriptAdmin(ctx)
	if err != nil {
		return nil, err
	}
	return admin.Bans(ctx)
}
