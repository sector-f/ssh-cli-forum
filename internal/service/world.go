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
	ErrRoomDescriptionTooLong = errors.New("room description is too long")
	ErrRoomFull               = errors.New("this room is full")
	ErrRoomClosed             = errors.New("you may not place items in this room")
	ErrRoomEntryDenied        = errors.New("you may not enter this room")
	ErrItemNotFound           = errors.New("item not found")
	ErrItemExists             = errors.New("an item with that name already exists")
	ErrItemNameInvalid        = errors.New("item name is invalid")
	ErrItemDescriptionEmpty   = errors.New("item description cannot be empty")
	ErrItemDescriptionTooLong = errors.New("item description is too long")
	ErrRoomMessageEmpty       = errors.New("message cannot be empty")
	ErrRoomMessageTooLong     = errors.New("message is too long")
	ErrRoomMessageInvalid     = errors.New("message must be a single line")
)

const (
	// WorldCommonsID is the shared room that belongs to nobody.
	WorldCommonsID = 1
	// WorldMaxItemsPerRoom caps how many items a room can hold.
	WorldMaxItemsPerRoom = 50

	WorldNameMaxLength        = 80
	WorldDescriptionMaxLength = 2000
	WorldMessageMaxLength     = 1000
	worldEventBuffer          = 128
)

var nextWorldSessionID atomic.Uint64

// WorldRoom is a member's personal room (OwnerID set) or the commons (OwnerID 0).
type WorldRoom struct {
	permissionRules // filled by Session.room

	ID          int
	OwnerID     int
	Owner       string
	Description string
	CreatedAt   time.Time
}

// Title is the heading shown for the room: the commons' name, or the owner's name.
func (r WorldRoom) Title() string {
	if r.ID == WorldCommonsID {
		return "The Commons"
	}
	return r.Owner + "'s room"
}

var roomEnter = Permission[WorldRoom]{
	Key:   "enter",
	Label: "Who may enter this room",
	// The commons has OwnerID 0, which no real user has.
	Privileged: func(r WorldRoom, u User) bool { return u.ID == r.OwnerID },
	Deny:       ErrRoomEntryDenied,
}

var roomPlace = Permission[WorldRoom]{
	Key:        "place",
	Label:      "Who may place items here",
	Privileged: func(r WorldRoom, u User) bool { return u.ID == r.OwnerID },
	Deny:       ErrRoomClosed,
}

var roomPermissions = PermissionSet[WorldRoom]{
	ObjectType: "room",
	Perms:      []Permission[WorldRoom]{roomEnter, roomPlace},
}

// Permissions returns the permissions every room has.
func (WorldRoom) Permissions() PermissionSet[WorldRoom] { return roomPermissions }

// CanEnter reports whether user may step into the room.
func (r WorldRoom) CanEnter(user User) error { return roomEnter.Check(r, user) }

// CanPlaceItem reports whether user may place an item in the room.
func (r WorldRoom) CanPlaceItem(user User) error { return roomPlace.Check(r, user) }

type WorldItem struct {
	ID          int
	RoomID      int
	Slug        string
	Name        string
	Description string
	CreatorID   int
	Creator     string
	CreatedAt   time.Time
}

func (s *Session) Room(ctx context.Context, roomID int) (WorldRoom, error) {
	if _, err := s.actor(ctx); err != nil {
		return WorldRoom{}, err
	}
	return s.room(ctx, roomID)
}

func (s *Session) UserRoom(ctx context.Context, username string) (WorldRoom, error) {
	if _, err := s.actor(ctx); err != nil {
		return WorldRoom{}, err
	}
	room, err := s.forum.store.GetWorldUserRoom(ctx, username)
	if err != nil {
		return WorldRoom{}, err
	}
	return s.room(ctx, room.ID)
}

// room loads a room together with its permission rules, so the result can
// answer CanEnter.
func (s *Session) room(ctx context.Context, roomID int) (WorldRoom, error) {
	room, err := s.forum.store.GetWorldRoomByID(ctx, roomID)
	if err != nil {
		return WorldRoom{}, err
	}
	room.rules, err = s.forum.store.RulesFor(ctx, roomPermissions.ObjectType, roomID)
	if err != nil {
		return WorldRoom{}, err
	}
	return room, nil
}

func (s *Session) SetRoomDescription(ctx context.Context, roomID int, description string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.room(ctx, roomID)
	if err != nil {
		return err
	}
	if err := room.CanManage(user); err != nil {
		return err
	}
	description = strings.TrimSpace(description)
	if len([]rune(description)) > WorldDescriptionMaxLength {
		return ErrRoomDescriptionTooLong
	}
	return s.forum.store.UpdateWorldRoomDescription(ctx, roomID, description)
}

// CanEnterRoom returns nil if the actor may step into the room.
func (s *Session) CanEnterRoom(ctx context.Context, roomID int) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.room(ctx, roomID)
	if err != nil {
		return err
	}
	return room.CanEnter(user)
}

func (s *Session) CreateItem(ctx context.Context, roomID int, name, description string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.room(ctx, roomID)
	if err != nil {
		return err
	}
	if err := room.CanPlaceItem(user); err != nil {
		return err
	}
	existing, err := s.forum.store.ListWorldItems(ctx, roomID)
	if err != nil {
		return err
	}
	if len(existing) >= WorldMaxItemsPerRoom {
		return ErrRoomFull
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
	return s.forum.store.CreateWorldItem(ctx, roomID, user.ID, name, slug, description)
}

func (s *Session) ListItems(ctx context.Context, roomID int) ([]WorldItem, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	if _, err := s.room(ctx, roomID); err != nil {
		return nil, err
	}
	return s.forum.store.ListWorldItems(ctx, roomID)
}

func (s *Session) Item(ctx context.Context, roomID int, slug string) (WorldItem, error) {
	if _, err := s.actor(ctx); err != nil {
		return WorldItem{}, err
	}
	if _, err := s.room(ctx, roomID); err != nil {
		return WorldItem{}, err
	}
	return s.forum.store.GetWorldItemBySlug(ctx, roomID, Slugify(slug))
}

func (s *Session) DeleteItem(ctx context.Context, roomID int, slug string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.room(ctx, roomID)
	if err != nil {
		return err
	}
	item, err := s.forum.store.GetWorldItemBySlug(ctx, roomID, Slugify(slug))
	if err != nil {
		return err
	}
	if err := requireCanRemoveItem(user, room, item); err != nil {
		return err
	}
	return s.forum.store.DeleteWorldItem(ctx, roomID, Slugify(slug))
}

func (s *Session) JoinRoom(ctx context.Context, roomID int) (WorldSubscription, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return WorldSubscription{}, err
	}
	s.forum.admission.Lock()
	defer s.forum.admission.Unlock()
	room, err := s.room(ctx, roomID)
	if err != nil {
		return WorldSubscription{}, err
	}
	if err := room.CanEnter(user); err != nil {
		return WorldSubscription{}, err
	}
	return s.forum.hub.Join(ctx, roomID, s.sessionID, user.ID, user.Username), nil
}

func (s *Session) Occupants(ctx context.Context, roomID int) ([]WorldOccupant, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	if _, err := s.room(ctx, roomID); err != nil {
		return nil, err
	}
	return s.forum.hub.Occupants(roomID), nil
}

func (s *Session) Say(ctx context.Context, roomID int, body string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	if !s.forum.hub.HasSession(roomID, s.sessionID) {
		return ErrPermissionDenied
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return ErrRoomMessageEmpty
	}
	if len([]rune(body)) > WorldMessageMaxLength {
		return ErrRoomMessageTooLong
	}
	for _, r := range body {
		if unicode.IsControl(r) {
			return ErrRoomMessageInvalid
		}
	}
	s.forum.hub.Publish(WorldMessage{RoomID: roomID, UserID: user.ID, Username: user.Username, Body: body, Timestamp: time.Now()})
	return nil
}

type WorldOccupant struct {
	UserID   int
	Username string
}

// WorldEventKind says what a WorldMessage is. The zero value is a spoken line.
type WorldEventKind int

const (
	WorldEventSay WorldEventKind = iota
	WorldEventEnter
	WorldEventLeave
)

type WorldMessage struct {
	Kind      WorldEventKind
	RoomID    int
	UserID    int
	Username  string
	Body      string
	Timestamp time.Time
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
	// cancel ends this subscription. It is the same once-guarded closure
	// returned to the subscriber, so the hub can end it too.
	cancel func()
}

// WorldHub maintains live room occupancy. Room state itself remains in storage.
type WorldHub struct {
	mu     sync.RWMutex
	nextID uint64
	rooms  map[int]map[uint64]worldSubscriber
}

func NewWorldHub() *WorldHub {
	return &WorldHub{rooms: make(map[int]map[uint64]worldSubscriber)}
}

func (h *WorldHub) Join(ctx context.Context, roomID int, sessionID uint64, userID int, username string) WorldSubscription {
	events := make(chan WorldMessage, worldEventBuffer)
	done := make(chan struct{})
	var once sync.Once
	h.mu.Lock()
	h.nextID++
	subID := h.nextID
	alreadyPresent := h.userPresentLocked(roomID, userID)
	if h.rooms[roomID] == nil {
		h.rooms[roomID] = make(map[uint64]worldSubscriber)
	}
	cancel := func() {
		once.Do(func() {
			h.mu.Lock()
			if subscribers := h.rooms[roomID]; subscribers != nil {
				if subscriber, ok := subscribers[subID]; ok {
					delete(subscribers, subID)
					close(subscriber.events)
				}
				if len(subscribers) == 0 {
					delete(h.rooms, roomID)
				}
			}
			stillPresent := h.userPresentLocked(roomID, userID)
			h.mu.Unlock()
			if !stillPresent {
				h.Publish(WorldMessage{Kind: WorldEventLeave, RoomID: roomID, UserID: userID, Username: username, Timestamp: time.Now()})
			}
			close(done)
		})
	}
	h.rooms[roomID][subID] = worldSubscriber{sessionID: sessionID, user: WorldOccupant{UserID: userID, Username: username}, events: events, cancel: cancel}
	occupants := h.occupantsLocked(roomID)
	h.mu.Unlock()
	if !alreadyPresent {
		h.Publish(WorldMessage{Kind: WorldEventEnter, RoomID: roomID, UserID: userID, Username: username, Timestamp: time.Now()})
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

// EvictUsers removes the given users from a room, as if each had disconnected:
// their subscriptions end, they stop receiving events, and a leave event is
// published. Users not present are ignored.
func (h *WorldHub) EvictUsers(roomID int, userIDs []int) {
	if len(userIDs) == 0 {
		return
	}
	deny := make(map[int]bool, len(userIDs))
	for _, id := range userIDs {
		deny[id] = true
	}
	h.mu.RLock()
	var cancels []func()
	for _, sub := range h.rooms[roomID] {
		if deny[sub.user.UserID] {
			cancels = append(cancels, sub.cancel)
		}
	}
	h.mu.RUnlock()
	for _, cancel := range cancels {
		cancel() // takes the write lock itself; must not run under the RLock
	}
}

func (h *WorldHub) userPresentLocked(roomID, userID int) bool {
	for _, s := range h.rooms[roomID] {
		if s.user.UserID == userID {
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

func (h *WorldHub) Publish(message WorldMessage) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, subscriber := range h.rooms[message.RoomID] {
		select {
		case subscriber.events <- message:
		default:
			select {
			case <-subscriber.events:
			default:
			}
			select {
			case subscriber.events <- message:
			default:
			}
		}
	}
}
