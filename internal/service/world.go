package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

var (
	ErrRoomNotFound           = errors.New("room not found")
	ErrRoomExists             = errors.New("a room with that name already exists")
	ErrRoomNameInvalid        = errors.New("room name is invalid")
	ErrRoomDescriptionTooLong = errors.New("room description is too long")
	ErrDoorNotFound           = errors.New("door not found")
	ErrDoorExists             = errors.New("a door with that name already exists")
	ErrDoorNameInvalid        = errors.New("door name is invalid")
	ErrDoorTargetInvalid      = errors.New("a door must lead to a different room")
	ErrItemNotFound           = errors.New("item not found")
	ErrItemExists             = errors.New("an item with that name already exists")
	ErrItemNameInvalid        = errors.New("item name is invalid")
	ErrItemDescriptionEmpty   = errors.New("item description cannot be empty")
	ErrItemDescriptionTooLong = errors.New("item description is too long")
	ErrRoomMessageEmpty       = errors.New("message cannot be empty")
	ErrRoomMessageTooLong     = errors.New("message is too long")
	ErrRoomMessageInvalid     = errors.New("message must be a single line")
	ErrScriptTooLong          = errors.New("script is too long")
	ErrItemNotScripted        = errors.New("that item has no active script")
	ErrVerbUnknown            = errors.New("that item does not support that verb")
	ErrVerbInvalid            = errors.New("verb or arguments are invalid")
	ErrTooManyScripts         = errors.New("too many scripted items")
	ErrScriptingDisabled      = errors.New("scripting is switched off on this server")
	ErrScriptsRestricted      = errors.New("scripts are restricted in this room")
	ErrScriptPolicyInvalid    = errors.New("a script policy is open, owner or off")
)

const (
	WorldNameMaxLength        = 80
	WorldDescriptionMaxLength = 2000
	WorldMessageMaxLength     = 1000
	WorldScriptMaxLength      = 16 * 1024
	worldEventBuffer          = 128
)

var nextWorldSessionID atomic.Uint64

type WorldRoom struct {
	ID          int
	Slug        string
	Name        string
	Description string
	OwnerID     int
	Owner       string
	CreatedAt   time.Time

	Script        string
	ScriptEnabled bool
	// Provenance of the script: who saved it last (0 and "" if unknown, as for
	// rows that predate tracking), when, and why it is switched off.
	ScriptAuthorID       int
	ScriptAuthor         string
	ScriptUpdatedAt      time.Time
	ScriptDisabledReason string
	// ScriptPolicy is what scripts the room runs: ScriptPolicyOpen, ScriptPolicyOwner
	// or ScriptPolicyOff.
	ScriptPolicy string
}

// The values of a room's script policy.
const (
	ScriptPolicyOpen  = "open"  // any member's scripts run (the default)
	ScriptPolicyOwner = "owner" // only scripts whose last editor is the room's owner run
	ScriptPolicyOff   = "off"   // no script runs
)

// ValidScriptPolicy reports whether policy is one of the three.
func ValidScriptPolicy(policy string) bool {
	switch policy {
	case ScriptPolicyOpen, ScriptPolicyOwner, ScriptPolicyOff:
		return true
	}
	return false
}

// ScriptMayRun is the one definition of what a room's script policy lets run: under
// "open" (or no policy) every script, under "owner" only scripts whose last editor
// is the room's owner, under "off" none. Save-time and load-time checks, the
// per-room cap (its SQL is tested against this) and what look shows all use it.
func ScriptMayRun(policy string, ownerID, authorID int) bool {
	switch policy {
	case ScriptPolicyOff:
		return false
	case ScriptPolicyOwner:
		return authorID == ownerID
	}
	return true
}

// ScriptPolicyLabel is how a policy reads to a member.
func ScriptPolicyLabel(policy string) string {
	switch policy {
	case ScriptPolicyOwner:
		return "owner only"
	case ScriptPolicyOff:
		return "off"
	}
	return "open"
}

type WorldDoor struct {
	ID             int
	RoomID         int
	TargetRoomID   int
	Slug           string
	Name           string
	TargetRoomSlug string
	TargetRoomName string
}

type WorldItem struct {
	ID          int
	RoomID      int
	Slug        string
	Name        string
	Description string
	CreatorID   int
	Creator     string
	CreatedAt   time.Time

	Script        string
	ScriptEnabled bool
	// Verbs are the verbs the script declared when it was saved (names, sorted).
	// A script with none, or an empty one, has an empty list.
	Verbs []string
	// ScriptActive is computed by the service, never stored: the script is enabled,
	// its room's policy lets it run and scripting is not switched off server-wide.
	// An item with ScriptEnabled but not ScriptActive is quiet, and its Verbs are
	// not on offer.
	ScriptActive bool
	// Provenance, as for WorldRoom.
	ScriptAuthorID       int
	ScriptAuthor         string
	ScriptUpdatedAt      time.Time
	ScriptDisabledReason string
}

// ScriptInfo describes one object's script as the caller may see it.
type ScriptInfo struct {
	Source         string
	Enabled        bool
	DisabledReason string    // why it is off, if the system or a person switched it off
	Author         string    // last editor; "" if unknown
	AuthorID       int       // 0 if unknown
	UpdatedAt      time.Time // zero if unknown
	Verbs          []string  // the verbs the script declares, as stored when it was saved
	CanEdit        bool      // the caller may change, enable and disable it and read its log
	// RoomPolicy is the script policy of the room the object is in. NotRunning is
	// why an enabled script is not running (scripting switched off, or the policy), or "" if it is.
	RoomPolicy string
	NotRunning string
}

// ScriptNotice is a message to a member about their scripts, such as one being
// switched off. It is shown once.
type ScriptNotice struct {
	ID        int
	Text      string
	CreatedAt time.Time
}

// MaxScriptNoticesPerUser bounds how many notices a member keeps; adding one past
// the limit drops the oldest.
const MaxScriptNoticesPerUser = 50

// ScriptWrite is what the store persists when a script is saved.
type ScriptWrite struct {
	Source  string
	Enabled bool
	// AuthorID is the member saving. It, and the save time, are recorded only when
	// the script is being enabled; disabling keeps the previous author and time
	// so that "who wrote this" survives a switch-off.
	AuthorID int
	// Reason is why the script is being disabled; ignored (and cleared) when enabling.
	Reason string
	// Verbs are the verbs the script declares, as found when it was compiled for
	// this save; empty for a disabled or blank script. Items only.
	Verbs []string
}

// Owner kinds for per-object script state.
const (
	WorldOwnerRoom = "room"
	WorldOwnerItem = "item"
)

type WorldStore interface {
	CreateWorldRoom(ctx context.Context, slug, name, description string, ownerID int) error
	ListWorldRooms(ctx context.Context) ([]WorldRoom, error)
	GetWorldRoomBySlug(ctx context.Context, slug string) (WorldRoom, error)
	GetWorldRoomByID(ctx context.Context, id int) (WorldRoom, error)
	UpdateWorldRoomDescription(ctx context.Context, roomID int, description string) error
	// SetWorldRoomScriptPolicy sets a room's script policy (see ValidScriptPolicy).
	SetWorldRoomScriptPolicy(ctx context.Context, roomID int, policy string) error
	CreateWorldDoorPair(ctx context.Context, roomID, targetRoomID int, name, slug, returnName, returnSlug string, createdBy int) error
	ListWorldDoors(ctx context.Context, roomID int) ([]WorldDoor, error)
	GetWorldDoorBySlug(ctx context.Context, roomID int, slug string) (WorldDoor, error)
	CreateWorldItem(ctx context.Context, roomID, creatorID int, name, slug, description string) error
	ListWorldItems(ctx context.Context, roomID int) ([]WorldItem, error)
	GetWorldItemBySlug(ctx context.Context, roomID int, slug string) (WorldItem, error)
	DeleteWorldItem(ctx context.Context, roomID int, slug string) error
	SetWorldRoomScript(ctx context.Context, roomID int, w ScriptWrite) error
	SetWorldItemScript(ctx context.Context, roomID int, slug string, w ScriptWrite) error
	// DisableWorldItemScript/DisableWorldRoomScript clear only the enabled flag
	// and record reason, leaving the source (and its author and time) intact, and
	// only if the stored source is still source, the version that failed. If the
	// author has saved a newer version in the meantime (or the object is gone)
	// nothing matches and nil is returned: that is not an error, and the new
	// version stays enabled.
	// changed reports whether a row was actually switched off.
	DisableWorldItemScript(ctx context.Context, itemID int, source, reason string) (changed bool, err error)
	DisableWorldRoomScript(ctx context.Context, roomID int, source, reason string) (changed bool, err error)
	// The script administration methods, including GetWorldScriptControl (the
	// server-wide switch and epoch, read in one query; defaults: enabled, 0) and
	// AddWorldScriptNotice (stores an unread notice for a member and returns its
	// id, dropping their oldest beyond MaxScriptNoticesPerUser).
	ScriptAdminStore
	// MarkWorldScriptNoticeRead marks one notice read. TakeWorldScriptNotices
	// returns a member's unread notices, oldest first, and marks them read.
	MarkWorldScriptNoticeRead(ctx context.Context, id int) error
	TakeWorldScriptNotices(ctx context.Context, userID int) ([]ScriptNotice, error)
	GetWorldObjectState(ctx context.Context, ownerKind string, ownerID int, key string) (string, bool, error)
	SetWorldObjectState(ctx context.Context, ownerKind string, ownerID int, key, value string) error
	CountWorldObjectState(ctx context.Context, ownerKind string, ownerID int) (int, error)
	// CountRunnableWorldItemScripts counts items in roomID with a non-empty, enabled
	// script that the room's policy lets run (ScriptMayRun, given the policy and
	// the room's owner), not counting excludeItemID.
	CountRunnableWorldItemScripts(ctx context.Context, roomID, excludeItemID int, policy string, ownerID int) (int, error)
	// CountEnabledWorldItemScriptsByCreator is the same across all rooms for the
	// items created by creatorID.
	CountEnabledWorldItemScriptsByCreator(ctx context.Context, creatorID, excludeItemID int) (int, error)
	// AddWorldItemIgnore is idempotent. RemoveWorldItemIgnore is too, and reports
	// whether the item had been ignored (a row was deleted).
	AddWorldItemIgnore(ctx context.Context, userID, itemID int) error
	RemoveWorldItemIgnore(ctx context.Context, userID, itemID int) (bool, error)
	// ListWorldItemIgnores returns every item ID userID ignores, in any room.
	ListWorldItemIgnores(ctx context.Context, userID int) ([]int, error)
	// ListIgnoredWorldItems returns the items in roomID that userID ignores.
	ListIgnoredWorldItems(ctx context.Context, userID, roomID int) ([]WorldItem, error)
}

// WorldAccess is the authenticated interface used by a terminal session.
type WorldAccess interface {
	SetItemScript(ctx context.Context, roomID int, slug, source string, enabled bool) error
	SetRoomScript(ctx context.Context, roomID int, source string, enabled bool) error
	ItemScript(ctx context.Context, roomID int, slug string) (ScriptInfo, error)
	RoomScript(ctx context.Context, roomID int) (ScriptInfo, error)
	ItemScriptLog(ctx context.Context, roomID int, slug string) ([]string, error)
	RoomScriptLog(ctx context.Context, roomID int) ([]string, error)
	ItemVerbs(ctx context.Context, roomID int, slug string) ([]string, error)
	UseItem(ctx context.Context, roomID int, slug, verb string, args []string) error
	// IgnoreItem hides what an item's script says from the caller only (all of
	// their sessions). UnignoreItem undoes it and reports whether the item had
	// been ignored. Both are idempotent: unignoring an item that was not ignored
	// is not an error, it returns false.
	// IgnoredItems lists the caller's ignored items in a room.
	IgnoreItem(ctx context.Context, roomID int, slug string) error
	UnignoreItem(ctx context.Context, roomID int, slug string) (wasIgnored bool, err error)
	IgnoredItems(ctx context.Context, roomID int) ([]WorldItem, error)
	// TakeScriptNotices returns the caller's unread script notices (oldest first)
	// and marks them read.
	TakeScriptNotices(ctx context.Context) ([]ScriptNotice, error)

	// SetScriptPolicy sets what scripts roomID runs (open, owner or off). Room owner
	// or administrator only. It reloads the room's scripts.
	SetScriptPolicy(ctx context.Context, roomID int, policy string) error

	// Script administration. Every one of these checks the administrator
	// capability itself; the terminal also hides the commands from everyone else.
	ScriptingStatus(ctx context.Context) (ScriptingStatus, error)
	SetScriptingEnabled(ctx context.Context, enabled bool) error
	ListScriptedObjects(ctx context.Context) ([]ScriptedObject, error)
	// DisableScript switches off the script on target ("room" or "room/item") and
	// reports whether it had been on. BanScripter suspends a member's scripting and
	// returns the paths of the scripts it switched off. UnbanScripter reports
	// whether there was a suspension.
	DisableScript(ctx context.Context, target, reason string) (changed bool, err error)
	BanScripter(ctx context.Context, username, reason string) (disabled []string, err error)
	UnbanScripter(ctx context.Context, username string) (wasBanned bool, err error)
	ScriptBans(ctx context.Context) ([]ScriptBan, error)

	ListRooms(ctx context.Context) ([]WorldRoom, error)
	GetRoomBySlug(ctx context.Context, slug string) (WorldRoom, error)
	CreateRoom(ctx context.Context, name, description string) (WorldRoom, error)
	SetRoomDescription(ctx context.Context, roomID int, description string) error
	CreateDoor(ctx context.Context, roomID int, name, targetSlug, returnName string) error
	ListDoors(ctx context.Context, roomID int) ([]WorldDoor, error)
	GetDoorBySlug(ctx context.Context, roomID int, slug string) (WorldDoor, error)
	CreateItem(ctx context.Context, roomID int, name, description string) error
	ListItems(ctx context.Context, roomID int) ([]WorldItem, error)
	GetItemBySlug(ctx context.Context, roomID int, slug string) (WorldItem, error)
	// ExamineItem returns the item like GetItemBySlug and also lets its script
	// react (on_examine) when the caller is in the room.
	ExamineItem(ctx context.Context, roomID int, slug string) (WorldItem, error)
	DeleteItem(ctx context.Context, roomID int, slug string) error
	JoinRoom(ctx context.Context, roomID int) (WorldSubscription, error)
	Occupants(ctx context.Context, roomID int) ([]WorldOccupant, error)
	Say(ctx context.Context, roomID int, body string) error
}

// WorldService composes persistent world storage with live, process-local presence.
type WorldService struct {
	store   WorldStore
	users   UserService
	hub     *WorldHub
	runtime *WorldScriptRuntime
}

// NewWorldService creates the world service and starts its script runtime. Call
// Close to stop the runtime.
func NewWorldService(store WorldStore, users UserService) *WorldService {
	return NewWorldServiceWithConfig(store, users, WorldScriptConfig{})
}

// NewWorldServiceWithConfig is NewWorldService with explicit script limits.
func NewWorldServiceWithConfig(store WorldStore, users UserService, cfg WorldScriptConfig) *WorldService {
	hub := NewWorldHub()
	rt := NewWorldScriptRuntime(store, hub, cfg)
	rt.Start(context.Background())
	return &WorldService{store: store, users: users, hub: hub, runtime: rt}
}

// Close stops the script runtime and discards all script state.
func (s *WorldService) Close() { s.runtime.Stop() }

// Sync blocks until the script runtime has handled all work queued before the
// call, then returns nil. It returns ErrScriptRuntimeStopped after Close, or
// ctx's error if ctx ends first.
//
// The guarantee rests on two facts. The runtime's inbox is a FIFO drained by a
// single goroutine, and every producer enqueues synchronously, before the call
// that caused the work returns: WorldHub.Publish (and so Say, Join and leave
// events), room activation and idling (Join and Cancel), ExamineItem, Reload
// (script saves and item deletes) and Forget. Anything a caller did before
// Sync therefore sits ahead of Sync's own closure, and once Sync returns it has
// been handled. Output that handling produced is delivered to subscribers
// synchronously, so it is already in their buffered Events channels.
//
// Limits: Sync does not cover time-driven ticks (those come from the runtime's
// clock, not the inbox; with a fake clock, Advance returns only once the loop
// has received the tick, which orders it before a following Sync), and it does
// not cover events the runtime dropped because its inbox was full.
//
// Production code never needs this. It exists so that tests can ask "has the
// runtime finished what I sent?" instead of sleeping.
func (s *WorldService) Sync(ctx context.Context) error { return s.runtime.Sync(ctx) }

func (s *WorldService) NewSession(actorID int) *WorldSession {
	return &WorldSession{
		store: s.store, users: s.users, hub: s.hub, runtime: s.runtime,
		actorID: actorID, sessionID: nextWorldSessionID.Add(1),
	}
}

type WorldSession struct {
	store     WorldStore
	users     UserService
	hub       *WorldHub
	runtime   *WorldScriptRuntime
	actorID   int
	sessionID uint64
}

func (s *WorldSession) actor(ctx context.Context) (User, error) {
	return ResolveActor(ctx, s.users, s.actorID)
}

func (s *WorldSession) ListRooms(ctx context.Context) ([]WorldRoom, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	rooms, err := s.store.ListWorldRooms(ctx)
	for i := range rooms {
		rooms[i].Script = ""
	}
	return rooms, err
}

func (s *WorldSession) GetRoomBySlug(ctx context.Context, slug string) (WorldRoom, error) {
	if _, err := s.actor(ctx); err != nil {
		return WorldRoom{}, err
	}
	room, err := s.store.GetWorldRoomBySlug(ctx, Slugify(slug))
	room.Script = "" // source is only available through RoomScript
	return room, err
}

func (s *WorldSession) CreateRoom(ctx context.Context, name, description string) (WorldRoom, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return WorldRoom{}, err
	}
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	slug := Slugify(name)
	if name == "" || slug == "" || len([]rune(name)) > WorldNameMaxLength {
		return WorldRoom{}, ErrRoomNameInvalid
	}
	if len([]rune(description)) > WorldDescriptionMaxLength {
		return WorldRoom{}, ErrRoomDescriptionTooLong
	}
	if err := s.store.CreateWorldRoom(ctx, slug, name, description, user.ID); err != nil {
		return WorldRoom{}, err
	}
	return s.store.GetWorldRoomBySlug(ctx, slug)
}

func (s *WorldSession) SetRoomDescription(ctx context.Context, roomID int, description string) error {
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
	description = strings.TrimSpace(description)
	if len([]rune(description)) > WorldDescriptionMaxLength {
		return ErrRoomDescriptionTooLong
	}
	return s.store.UpdateWorldRoomDescription(ctx, roomID, description)
}

func (s *WorldSession) roomByID(ctx context.Context, roomID int) (WorldRoom, error) {
	return s.store.GetWorldRoomByID(ctx, roomID)
}

func (s *WorldSession) CreateDoor(ctx context.Context, roomID int, name, targetSlug, returnName string) error {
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
	target, err := s.store.GetWorldRoomBySlug(ctx, Slugify(targetSlug))
	if err != nil {
		return err
	}
	if room.ID == target.ID {
		return ErrDoorTargetInvalid
	}

	name = strings.TrimSpace(name)
	if strings.TrimSpace(returnName) == "" {
		returnName = room.Name
	}
	returnName = strings.TrimSpace(returnName)
	slug, reverseSlug := Slugify(name), Slugify(returnName)
	if name == "" || returnName == "" || slug == "" || reverseSlug == "" ||
		len([]rune(name)) > WorldNameMaxLength || len([]rune(returnName)) > WorldNameMaxLength {
		return ErrDoorNameInvalid
	}
	return s.store.CreateWorldDoorPair(ctx, room.ID, target.ID, name, slug, returnName, reverseSlug, user.ID)
}

func (s *WorldSession) ListDoors(ctx context.Context, roomID int) ([]WorldDoor, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	if _, err := s.roomByID(ctx, roomID); err != nil {
		return nil, err
	}
	return s.store.ListWorldDoors(ctx, roomID)
}

func (s *WorldSession) GetDoorBySlug(ctx context.Context, roomID int, slug string) (WorldDoor, error) {
	if _, err := s.actor(ctx); err != nil {
		return WorldDoor{}, err
	}
	if _, err := s.roomByID(ctx, roomID); err != nil {
		return WorldDoor{}, err
	}
	return s.store.GetWorldDoorBySlug(ctx, roomID, Slugify(slug))
}

func (s *WorldSession) CreateItem(ctx context.Context, roomID int, name, description string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	if _, err := s.roomByID(ctx, roomID); err != nil {
		return err
	}
	name, description = strings.TrimSpace(name), strings.TrimSpace(description)
	slug := Slugify(name)
	if name == "" || slug == "" || len([]rune(name)) > WorldNameMaxLength {
		return ErrItemNameInvalid
	}
	if description == "" {
		return ErrItemDescriptionEmpty
	}
	if len([]rune(description)) > WorldDescriptionMaxLength {
		return ErrItemDescriptionTooLong
	}
	if err := s.store.CreateWorldItem(ctx, roomID, user.ID, name, slug, description); err != nil {
		return err
	}
	s.hub.Publish(WorldMessage{Kind: WorldEventEmote, RoomID: roomID, UserID: user.ID, Username: user.Username,
		Body: user.Username + " places " + name + " here.", Timestamp: time.Now()})
	return nil
}

func (s *WorldSession) ListItems(ctx context.Context, roomID int) ([]WorldItem, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	room, err := s.roomByID(ctx, roomID)
	if err != nil {
		return nil, err
	}
	items, err := s.store.ListWorldItems(ctx, roomID)
	for i := range items {
		items[i].ScriptActive = s.scriptActive(room, items[i])
		items[i].Script = "" // source is only available through ItemScript
	}
	return items, err
}

func (s *WorldSession) GetItemBySlug(ctx context.Context, roomID int, slug string) (WorldItem, error) {
	_, item, err := s.lookupItem(ctx, roomID, slug)
	return item, err
}

// lookupItem resolves the acting user and the item, with the script source
// blanked (it is only available through ItemScript).
func (s *WorldSession) lookupItem(ctx context.Context, roomID int, slug string) (User, WorldItem, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return User{}, WorldItem{}, err
	}
	room, err := s.roomByID(ctx, roomID)
	if err != nil {
		return User{}, WorldItem{}, err
	}
	item, err := s.store.GetWorldItemBySlug(ctx, roomID, Slugify(slug))
	item.ScriptActive = s.scriptActive(room, item)
	item.Script = ""
	return user, item, err
}

// ExamineItem is GetItemBySlug plus an "examine" event for the item's script,
// if the caller is present in the room. The event is queued, never awaited:
// whatever the script says in response arrives later as ordinary room events.
func (s *WorldSession) ExamineItem(ctx context.Context, roomID int, slug string) (WorldItem, error) {
	user, item, err := s.lookupItem(ctx, roomID, slug)
	if err != nil {
		return item, err
	}
	if item.ScriptActive && s.hub.HasSession(roomID, s.sessionID) {
		s.runtime.Examine(roomID, item.ID, user.Username)
	}
	return item, nil
}

func (s *WorldSession) DeleteItem(ctx context.Context, roomID int, slug string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.roomByID(ctx, roomID)
	if err != nil {
		return err
	}
	item, err := s.store.GetWorldItemBySlug(ctx, roomID, Slugify(slug))
	if err != nil {
		return err
	}
	if item.CreatorID != user.ID {
		if err := requireRoomOwnerOrAdmin(user, room); err != nil {
			return err
		}
	}
	if err := s.store.DeleteWorldItem(ctx, roomID, Slugify(slug)); err != nil {
		return err
	}
	s.runtime.Reload(roomID)
	s.runtime.Forget(WorldOwnerItem, item.ID)
	s.hub.forgetItem(item.ID) // storage cascades its ignore rows; drop the live copies too
	s.hub.Publish(WorldMessage{Kind: WorldEventEmote, RoomID: roomID, UserID: user.ID, Username: user.Username,
		Body: user.Username + " removes " + item.Name + ".", Timestamp: time.Now()})
	return nil
}

func (s *WorldSession) JoinRoom(ctx context.Context, roomID int) (WorldSubscription, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return WorldSubscription{}, err
	}
	if _, err := s.roomByID(ctx, roomID); err != nil {
		return WorldSubscription{}, err
	}
	// Load the member's ignore list and register the subscriber as one step with
	// respect to ignore/unignore, so a concurrent change is never overwritten by a
	// stale list.
	s.hub.ignoreMu.Lock()
	defer s.hub.ignoreMu.Unlock()
	ignored, err := s.store.ListWorldItemIgnores(ctx, user.ID)
	if err != nil {
		return WorldSubscription{}, err
	}
	return s.hub.JoinIgnoring(ctx, roomID, s.sessionID, user.ID, user.Username, ignored), nil
}

func (s *WorldSession) Occupants(ctx context.Context, roomID int) ([]WorldOccupant, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	if _, err := s.roomByID(ctx, roomID); err != nil {
		return nil, err
	}
	return s.hub.Occupants(roomID), nil
}

func (s *WorldSession) Say(ctx context.Context, roomID int, body string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	if !s.hub.HasSession(roomID, s.sessionID) {
		return ErrPermissionDenied
	}
	body, err = sanitizeWorldLine(body)
	if err != nil {
		return err
	}
	s.hub.Publish(WorldMessage{RoomID: roomID, UserID: user.ID, Username: user.Username, Body: body, Timestamp: time.Now()})
	return nil
}

// sanitizeWorldLine applies the single rule for any text that becomes a line in
// a room, whether typed by a member or emitted by a script: trimmed, non-empty,
// bounded, and free of control characters (so it cannot span lines or carry
// terminal escapes).
func sanitizeWorldLine(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", ErrRoomMessageEmpty
	}
	if len([]rune(body)) > WorldMessageMaxLength {
		return "", ErrRoomMessageTooLong
	}
	for _, r := range body {
		if unicode.IsControl(r) {
			return "", ErrRoomMessageInvalid
		}
	}
	return body, nil
}

type WorldOccupant struct {
	UserID   int
	Username string
}

// WorldEventKind tags what a WorldMessage represents. The zero value is
// WorldEventSay, so existing construction keeps meaning "someone spoke".
type WorldEventKind string

const (
	WorldEventSay   WorldEventKind = ""      // "<name>: <body>"
	WorldEventEnter WorldEventKind = "enter" // someone entered the room
	WorldEventLeave WorldEventKind = "leave" // someone left the room
	WorldEventEmote WorldEventKind = "emote" // a system/flavor line; Body is shown verbatim
)

type WorldMessage struct {
	Kind      WorldEventKind
	RoomID    int
	UserID    int
	Username  string
	Body      string
	Timestamp time.Time

	// SourceItemID is the item whose script produced this line, or 0 for anything
	// else (human chat, enter/leave, item placement, room scripts). The hub uses
	// it to honour a member's ignore list.
	SourceItemID int

	// fromScript marks output produced by a world script. The runtime never
	// feeds these back to scripts, which prevents feedback loops.
	fromScript bool
}

type WorldSubscription struct {
	Occupants []WorldOccupant
	Events    <-chan WorldMessage
	Cancel    func()
}

type worldSubscriber struct {
	sessionID uint64
	user      WorldOccupant
	events    chan WorldMessage
}

// WorldHub maintains live room occupancy. Room state itself remains in storage.
type WorldHub struct {
	mu       sync.RWMutex
	nextID   uint64
	rooms    map[int]map[uint64]worldSubscriber
	observer WorldObserver

	// ignores holds, for every user with at least one subscriber (in any room),
	// the items whose script output that user does not want. Guarded by mu. An
	// entry exists exactly as long as the user has subscribers, so it cannot leak.
	ignores map[int]*ignoreSet
	// ignoreMu serialises changes to a user's ignore list (store write plus hub
	// update) against loading it when the user's first subscriber joins, so a
	// join cannot install a list that a concurrent ignore/unignore has made stale.
	// It is taken before mu, never while holding mu.
	ignoreMu sync.Mutex
}

type ignoreSet struct {
	items       map[int]struct{}
	subscribers int
}

// WorldObserver is notified of room lifecycle and every published event. It is
// called without the hub's lock held, but methods should still be quick: they
// run on the goroutine that triggered the event.
type WorldObserver interface {
	RoomActivated(roomID int)
	RoomIdled(roomID int)
	Observe(msg WorldMessage)
}

// SetObserver installs (or, with nil, removes) the hub's observer.
func (h *WorldHub) SetObserver(observer WorldObserver) {
	h.mu.Lock()
	h.observer = observer
	h.mu.Unlock()
}

func (h *WorldHub) currentObserver() WorldObserver {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.observer
}

func NewWorldHub() *WorldHub {
	return &WorldHub{rooms: make(map[int]map[uint64]worldSubscriber), ignores: make(map[int]*ignoreSet)}
}

func (h *WorldHub) Join(ctx context.Context, roomID int, sessionID uint64, userID int, username string) WorldSubscription {
	return h.JoinIgnoring(ctx, roomID, sessionID, userID, username, nil)
}

// JoinIgnoring is Join for a user whose persistent ignore list is ignored. The
// list only takes effect if this is the user's first live subscriber: otherwise
// the hub already holds a list that ignore/unignore calls have kept current.
func (h *WorldHub) JoinIgnoring(ctx context.Context, roomID int, sessionID uint64, userID int, username string, ignored []int) WorldSubscription {
	events := make(chan WorldMessage, worldEventBuffer)
	h.mu.Lock()
	set := h.ignores[userID]
	if set == nil {
		set = &ignoreSet{items: make(map[int]struct{}, len(ignored))}
		for _, id := range ignored {
			set.items[id] = struct{}{}
		}
		h.ignores[userID] = set
	}
	set.subscribers++
	h.nextID++
	subID := h.nextID
	activated := false
	if h.rooms[roomID] == nil {
		h.rooms[roomID] = make(map[uint64]worldSubscriber)
		activated = true
	}
	alreadyPresent := h.userPresentLocked(roomID, userID)
	h.rooms[roomID][subID] = worldSubscriber{sessionID: sessionID, user: WorldOccupant{UserID: userID, Username: username}, events: events}
	occupants := h.occupantsLocked(roomID)
	observer := h.observer
	h.mu.Unlock()

	if activated && observer != nil {
		observer.RoomActivated(roomID)
	}
	if !alreadyPresent {
		h.Publish(WorldMessage{Kind: WorldEventEnter, RoomID: roomID, UserID: userID, Username: username, Timestamp: time.Now()})
	}

	done := make(chan struct{})
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			h.mu.Lock()
			stillPresent, idled := false, false
			if subscribers := h.rooms[roomID]; subscribers != nil {
				if subscriber, ok := subscribers[subID]; ok {
					delete(subscribers, subID)
					close(subscriber.events)
					if set := h.ignores[userID]; set != nil {
						if set.subscribers--; set.subscribers <= 0 {
							delete(h.ignores, userID)
						}
					}
				}
				stillPresent = h.userPresentLocked(roomID, userID)
				if len(subscribers) == 0 {
					delete(h.rooms, roomID)
					idled = true
				}
			}
			observer := h.observer
			h.mu.Unlock()
			if !stillPresent {
				h.Publish(WorldMessage{Kind: WorldEventLeave, RoomID: roomID, UserID: userID, Username: username, Timestamp: time.Now()})
			}
			if idled && observer != nil {
				observer.RoomIdled(roomID)
			}
			close(done)
		})
	}
	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				cancel()
			case <-done:
			}
		}()
	}
	return WorldSubscription{Occupants: occupants, Events: events, Cancel: cancel}
}

func (h *WorldHub) userPresentLocked(roomID, userID int) bool {
	for _, subscriber := range h.rooms[roomID] {
		if subscriber.user.UserID == userID {
			return true
		}
	}
	return false
}

func (h *WorldHub) occupantsLocked(roomID int) []WorldOccupant {
	byUser := make(map[int]WorldOccupant)
	for _, subscriber := range h.rooms[roomID] {
		byUser[subscriber.user.UserID] = subscriber.user
	}
	occupants := make([]WorldOccupant, 0, len(byUser))
	for _, occupant := range byUser {
		occupants = append(occupants, occupant)
	}
	sort.Slice(occupants, func(i, j int) bool {
		return strings.ToLower(occupants[i].Username) < strings.ToLower(occupants[j].Username)
	})
	return occupants
}

func (h *WorldHub) Occupants(roomID int) []WorldOccupant {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.occupantsLocked(roomID)
}

func (h *WorldHub) HasUser(roomID, userID int) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, subscriber := range h.rooms[roomID] {
		if subscriber.user.UserID == userID {
			return true
		}
	}
	return false
}

func (h *WorldHub) HasSession(roomID int, sessionID uint64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, subscriber := range h.rooms[roomID] {
		if subscriber.sessionID == sessionID {
			return true
		}
	}
	return false
}

// deliver sends without ever blocking the publisher: if a subscriber's buffer is
// full, its oldest event is discarded to make room.
func deliver(events chan WorldMessage, message WorldMessage) {
	select {
	case events <- message:
	default:
		select {
		case <-events:
		default:
		}
		select {
		case events <- message:
		default:
		}
	}
}

// SetItemIgnored updates a connected user's live ignore list. A user with no
// subscribers has no list here: theirs is loaded from storage when they join.
func (h *WorldHub) SetItemIgnored(userID, itemID int, ignored bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	set := h.ignores[userID]
	if set == nil {
		return
	}
	if ignored {
		set.items[itemID] = struct{}{}
	} else {
		delete(set.items, itemID)
	}
}

// forgetItem removes a deleted item from every connected user's ignore list.
func (h *WorldHub) forgetItem(itemID int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, set := range h.ignores {
		delete(set.items, itemID)
	}
}

// ignoresLocked reports whether userID ignores the item that produced message.
// It does nothing at all for the vast majority of messages (SourceItemID 0).
func (h *WorldHub) ignoresLocked(userID int, message WorldMessage) bool {
	if message.SourceItemID == 0 {
		return false
	}
	set := h.ignores[userID]
	if set == nil {
		return false
	}
	_, ignored := set.items[message.SourceItemID]
	return ignored
}

func (h *WorldHub) Publish(message WorldMessage) {
	h.mu.RLock()
	for _, subscriber := range h.rooms[message.RoomID] {
		if h.ignoresLocked(subscriber.user.UserID, message) {
			continue
		}
		deliver(subscriber.events, message)
	}
	observer := h.observer
	h.mu.RUnlock()
	if observer != nil {
		observer.Observe(message)
	}
}

// NotifyUser shows a notice to userID right now, if they are connected: one
// "* [notice] ..." line to each of their sessions (a session has one subscriber at
// a time, but sessions are deduplicated by ID regardless of the room they are in).
// It reports whether anyone received it; if not, the caller keeps the notice for
// the member's next session.
func (h *WorldHub) NotifyUser(userID int, text string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	seen := make(map[uint64]struct{})
	delivered := false
	for roomID, subscribers := range h.rooms {
		for _, subscriber := range subscribers {
			if subscriber.user.UserID != userID {
				continue
			}
			if _, dup := seen[subscriber.sessionID]; dup {
				continue
			}
			seen[subscriber.sessionID] = struct{}{}
			deliver(subscriber.events, WorldMessage{Kind: WorldEventEmote, RoomID: roomID,
				Body: "* [notice] " + text, Timestamp: time.Now()})
			delivered = true
		}
	}
	return delivered
}

// activeRoomIDs lists the rooms that have at least one subscriber.
func (h *WorldHub) activeRoomIDs() []int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ids := make([]int, 0, len(h.rooms))
	for id, subscribers := range h.rooms {
		if len(subscribers) > 0 {
			ids = append(ids, id)
		}
	}
	sort.Ints(ids)
	return ids
}

// Tell delivers message only to the named user's subscribers in the room.
func (h *WorldHub) Tell(roomID int, username string, message WorldMessage) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, subscriber := range h.rooms[roomID] {
		if subscriber.user.Username == username && !h.ignoresLocked(subscriber.user.UserID, message) {
			deliver(subscriber.events, message)
		}
	}
}
