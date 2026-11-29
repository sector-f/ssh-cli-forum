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
	ErrScriptFailed           = errors.New("the script failed; its author can see details in the script log")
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
	CreateWorldDoorPair(ctx context.Context, roomID, targetRoomID int, name, slug, returnName, returnSlug string, createdBy int) error
	ListWorldDoors(ctx context.Context, roomID int) ([]WorldDoor, error)
	GetWorldDoorBySlug(ctx context.Context, roomID int, slug string) (WorldDoor, error)
	CreateWorldItem(ctx context.Context, roomID, creatorID int, name, slug, description string) error
	ListWorldItems(ctx context.Context, roomID int) ([]WorldItem, error)
	GetWorldItemBySlug(ctx context.Context, roomID int, slug string) (WorldItem, error)
	DeleteWorldItem(ctx context.Context, roomID int, slug string) error
	SetWorldRoomScript(ctx context.Context, roomID int, source string, enabled bool) error
	SetWorldItemScript(ctx context.Context, roomID int, slug, source string, enabled bool) error
	// DisableWorldItemScript/DisableWorldRoomScript clear only the enabled flag,
	// leaving the source intact, and only if the stored source is still source,
	// the version that failed. If the author has saved a newer version in the
	// meantime (or the object is gone) nothing matches and nil is returned: that
	// is not an error, and the new version stays enabled.
	DisableWorldItemScript(ctx context.Context, itemID int, source string) error
	DisableWorldRoomScript(ctx context.Context, roomID int, source string) error
	GetWorldObjectState(ctx context.Context, ownerKind string, ownerID int, key string) (string, bool, error)
	SetWorldObjectState(ctx context.Context, ownerKind string, ownerID int, key, value string) error
	CountWorldObjectState(ctx context.Context, ownerKind string, ownerID int) (int, error)
	// CountEnabledWorldItemScripts counts items in roomID with a non-empty,
	// enabled script, not counting excludeItemID.
	CountEnabledWorldItemScripts(ctx context.Context, roomID, excludeItemID int) (int, error)
	// CountEnabledWorldItemScriptsByCreator is the same across all rooms for the
	// items created by creatorID.
	CountEnabledWorldItemScriptsByCreator(ctx context.Context, creatorID, excludeItemID int) (int, error)
}

// WorldAccess is the authenticated interface used by a terminal session.
type WorldAccess interface {
	SetItemScript(ctx context.Context, roomID int, slug, source string, enabled bool) error
	SetRoomScript(ctx context.Context, roomID int, source string, enabled bool) error
	ItemScript(ctx context.Context, roomID int, slug string) (source string, enabled bool, err error)
	RoomScript(ctx context.Context, roomID int) (source string, enabled bool, err error)
	ItemScriptLog(ctx context.Context, roomID int, slug string) ([]string, error)
	RoomScriptLog(ctx context.Context, roomID int) ([]string, error)
	ItemVerbs(ctx context.Context, roomID int, slug string) ([]string, error)
	UseItem(ctx context.Context, roomID int, slug, verb string, args []string) error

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
	if _, err := s.roomByID(ctx, roomID); err != nil {
		return nil, err
	}
	items, err := s.store.ListWorldItems(ctx, roomID)
	for i := range items {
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
	if _, err := s.roomByID(ctx, roomID); err != nil {
		return User{}, WorldItem{}, err
	}
	item, err := s.store.GetWorldItemBySlug(ctx, roomID, Slugify(slug))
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
	if item.ScriptEnabled && s.hub.HasSession(roomID, s.sessionID) {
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
	return s.hub.Join(ctx, roomID, s.sessionID, user.ID, user.Username), nil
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
	return &WorldHub{rooms: make(map[int]map[uint64]worldSubscriber)}
}

func (h *WorldHub) Join(ctx context.Context, roomID int, sessionID uint64, userID int, username string) WorldSubscription {
	events := make(chan WorldMessage, worldEventBuffer)
	h.mu.Lock()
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

func (h *WorldHub) Publish(message WorldMessage) {
	h.mu.RLock()
	for _, subscriber := range h.rooms[message.RoomID] {
		deliver(subscriber.events, message)
	}
	observer := h.observer
	h.mu.RUnlock()
	if observer != nil {
		observer.Observe(message)
	}
}

// Tell delivers message only to the named user's subscribers in the room.
func (h *WorldHub) Tell(roomID int, username string, message WorldMessage) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, subscriber := range h.rooms[roomID] {
		if subscriber.user.Username == username {
			deliver(subscriber.events, message)
		}
	}
}
