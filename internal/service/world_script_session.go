package service

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

// Script-related operations of a world session. Item scripts may be edited by
// the item's creator or the room's owner/admin; room scripts by the room's
// owner/admin. Reading a script's source or log needs the same permission.

// scriptTarget is the object a script operation refers to.
type scriptTarget struct {
	room   WorldRoom
	item   *WorldItem // nil for the room itself
	key    objectKey
	source string
	on     bool
}

func (s *WorldSession) scriptTarget(ctx context.Context, roomID int, slug string, isRoom bool) (scriptTarget, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return scriptTarget{}, err
	}
	room, err := s.roomByID(ctx, roomID)
	if err != nil {
		return scriptTarget{}, err
	}
	if isRoom {
		if err := requireRoomOwnerOrAdmin(user, room); err != nil {
			return scriptTarget{}, err
		}
		return scriptTarget{room: room, key: objectKey{WorldOwnerRoom, room.ID}, source: room.Script, on: room.ScriptEnabled}, nil
	}
	item, err := s.store.GetWorldItemBySlug(ctx, roomID, Slugify(slug))
	if err != nil {
		return scriptTarget{}, err
	}
	if item.CreatorID != user.ID {
		if err := requireRoomOwnerOrAdmin(user, room); err != nil {
			return scriptTarget{}, err
		}
	}
	return scriptTarget{room: room, item: &item, key: objectKey{WorldOwnerItem, item.ID}, source: item.Script, on: item.ScriptEnabled}, nil
}

func (s *WorldSession) setScript(ctx context.Context, roomID int, slug string, isRoom bool, source string, enabled bool) error {
	target, err := s.scriptTarget(ctx, roomID, slug, isRoom)
	if err != nil {
		return err
	}
	if len(source) > WorldScriptMaxLength {
		return ErrScriptTooLong
	}
	if enabled && strings.TrimSpace(source) != "" {
		if !isRoom {
			if err := s.checkScriptCaps(ctx, *target.item); err != nil {
				return err
			}
		}
		if err := s.runtime.CheckSource(ctx, source); err != nil {
			return err
		}
	}
	if isRoom {
		err = s.store.SetWorldRoomScript(ctx, roomID, source, enabled)
	} else {
		err = s.store.SetWorldItemScript(ctx, roomID, target.item.Slug, source, enabled)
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

func (s *WorldSession) ItemScript(ctx context.Context, roomID int, slug string) (string, bool, error) {
	target, err := s.scriptTarget(ctx, roomID, slug, false)
	return target.source, target.on, err
}

func (s *WorldSession) RoomScript(ctx context.Context, roomID int) (string, bool, error) {
	target, err := s.scriptTarget(ctx, roomID, "", true)
	return target.source, target.on, err
}

func (s *WorldSession) ItemScriptLog(ctx context.Context, roomID int, slug string) ([]string, error) {
	target, err := s.scriptTarget(ctx, roomID, slug, false)
	if err != nil {
		return nil, err
	}
	return s.runtime.ScriptLog(target.key.kind, target.key.id), nil
}

func (s *WorldSession) RoomScriptLog(ctx context.Context, roomID int) ([]string, error) {
	target, err := s.scriptTarget(ctx, roomID, "", true)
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
	return s.runtime.ItemVerbs(ctx, roomID, item)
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
	return s.runtime.UseItem(ctx, roomID, item.ID, user.Username, verb, args)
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
