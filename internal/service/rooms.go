package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

var (
	ErrRoomNotFound           = fmt.Errorf("room %w", ErrNotFound)
	ErrRoomDescriptionTooLong = errors.New("room description is too long")
	ErrRoomFull               = errors.New("this room is full")
	ErrRoomClosed             = errors.New("you may not place items in this room")
	ErrRoomEntryDenied        = errors.New("you may not enter this room")
	ErrItemNotFound           = fmt.Errorf("item %w", ErrNotFound)
	ErrItemExists             = errors.New("an item with that name already exists")
	ErrItemNameInvalid        = errors.New("item name is invalid")
	ErrItemDescriptionEmpty   = errors.New("item description cannot be empty")
	ErrItemDescriptionTooLong = errors.New("item description is too long")
	ErrRoomMessageEmpty       = errors.New("message cannot be empty")
	ErrRoomMessageTooLong     = errors.New("message is too long")
	ErrRoomMessageInvalid     = errors.New("message must be a single line")
)

const (
	// ChatRoomID is the ID of the shared room, which belongs to nobody.
	ChatRoomID = 1
	// MaxItemsPerRoom caps how many items a room can hold.
	MaxItemsPerRoom = 50

	ItemNameMaxLength    = 80
	DescriptionMaxLength = 2000
	MessageMaxLength     = 1000
	eventBuffer          = 128
)

// Room is a member's personal room (OwnerID set) or the chat room (OwnerID 0).
type Room struct {
	ID          int
	OwnerID     int
	Owner       string
	Description string
	CreatedAt   time.Time
}

// Title returns the heading shown for the room. The heading is "Chat" for the
// chat room, or the owner's name followed by "'s room" for a personal room.
func (r Room) Title() string {
	if r.ID == ChatRoomID {
		return "Chat"
	}
	return r.Owner + "'s room"
}

type Item struct {
	ID          int
	RoomID      int
	Slug        string
	Name        string
	Description string
	CreatorID   int
	Creator     string
	CreatedAt   time.Time
}

func (s *Session) Room(ctx context.Context, roomID int) (Room, error) {
	if _, err := s.actor(ctx); err != nil {
		return Room{}, err
	}
	return s.forum.store.GetRoomByID(ctx, roomID)
}

func (s *Session) UserRoom(ctx context.Context, username string) (Room, error) {
	if _, err := s.actor(ctx); err != nil {
		return Room{}, err
	}
	return s.forum.store.GetUserRoom(ctx, username)
}

func (s *Session) SetRoomDescription(ctx context.Context, roomID int, description string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.forum.store.GetRoomByID(ctx, roomID)
	if err != nil {
		return err
	}
	if !room.CanManage(user) {
		return ErrPermissionDenied
	}
	description = strings.TrimSpace(description)
	if len([]rune(description)) > DescriptionMaxLength {
		return ErrRoomDescriptionTooLong
	}
	return s.forum.store.UpdateRoomDescription(ctx, roomID, description)
}

// CanEnterRoom returns nil if the actor may step into the room.
func (s *Session) CanEnterRoom(ctx context.Context, roomID int) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.forum.store.GetRoomByID(ctx, roomID)
	if err != nil {
		return err
	}
	return s.canEnter(ctx, user, room)
}

func (s *Session) CreateItem(ctx context.Context, roomID int, name, description string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.forum.store.GetRoomByID(ctx, roomID)
	if err != nil {
		return err
	}
	if err := s.canPlace(ctx, user, room); err != nil {
		return err
	}
	existing, err := s.forum.store.ListItems(ctx, roomID)
	if err != nil {
		return err
	}
	if len(existing) >= MaxItemsPerRoom {
		return ErrRoomFull
	}
	name, description = strings.TrimSpace(name), strings.TrimSpace(description)
	slug := Slugify(name)
	if name == "" || slug == "" || len([]rune(name)) > ItemNameMaxLength {
		return ErrItemNameInvalid
	}
	if description == "" {
		return ErrItemDescriptionEmpty
	}
	if len([]rune(description)) > DescriptionMaxLength {
		return ErrItemDescriptionTooLong
	}
	return s.forum.store.CreateItem(ctx, roomID, user.ID, name, slug, description)
}

func (s *Session) ListItems(ctx context.Context, roomID int) ([]Item, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	if _, err := s.forum.store.GetRoomByID(ctx, roomID); err != nil {
		return nil, err
	}
	return s.forum.store.ListItems(ctx, roomID)
}

func (s *Session) Item(ctx context.Context, roomID int, slug string) (Item, error) {
	if _, err := s.actor(ctx); err != nil {
		return Item{}, err
	}
	if _, err := s.forum.store.GetRoomByID(ctx, roomID); err != nil {
		return Item{}, err
	}
	return s.forum.store.GetItemBySlug(ctx, roomID, Slugify(slug))
}

func (s *Session) DeleteItem(ctx context.Context, roomID int, slug string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	room, err := s.forum.store.GetRoomByID(ctx, roomID)
	if err != nil {
		return err
	}
	item, err := s.forum.store.GetItemBySlug(ctx, roomID, Slugify(slug))
	if err != nil {
		return err
	}
	if item.CreatorID != user.ID && !room.CanManage(user) {
		return ErrPermissionDenied
	}
	return s.forum.store.DeleteItem(ctx, roomID, Slugify(slug))
}

// JoinRoom puts the actor in the room and returns the handle that holds their
// place there. The caller must call Leave when the member leaves.
func (s *Session) JoinRoom(ctx context.Context, roomID int) (*Presence, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return nil, err
	}
	s.forum.admission.Lock()
	defer s.forum.admission.Unlock()
	room, err := s.forum.store.GetRoomByID(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if err := s.canEnter(ctx, user, room); err != nil {
		return nil, err
	}
	presence := s.forum.hub.Join(roomID, user.ID, user.Username)
	presence.session = s
	return presence, nil
}

func (s *Session) Occupants(ctx context.Context, roomID int) ([]Occupant, error) {
	if _, err := s.actor(ctx); err != nil {
		return nil, err
	}
	if _, err := s.forum.store.GetRoomByID(ctx, roomID); err != nil {
		return nil, err
	}
	return s.forum.hub.Occupants(roomID), nil
}

// Presence is one terminal's membership of a room. While a terminal holds a
// Presence, its member is in the room. The presence ends when Leave is called or
// when the hub evicts the occupant, and the hub then closes Events.
type Presence struct {
	Events    <-chan RoomEvent
	Occupants []Occupant // the occupants who were present when the member arrived

	session *Session
	roomID  int
	hub     *Hub
	subID   uint64
	cancel  func()
	left    atomic.Bool
}

// Say sends body to everyone in the room. It returns ErrPermissionDenied after
// the presence has ended.
func (p *Presence) Say(ctx context.Context, body string) error {
	return p.speak(ctx, EventSay, body)
}

// Emote shows everyone in the room something the member does, such as "waves".
// It validates the text in the same way as Say.
func (p *Presence) Emote(ctx context.Context, action string) error {
	return p.speak(ctx, EventEmote, action)
}

// speak checks body and publishes it to the room as an event of the given kind.
func (p *Presence) speak(ctx context.Context, kind RoomEventKind, body string) error {
	user, err := p.session.actor(ctx)
	if err != nil {
		return err
	}
	if !p.hub.Has(p.roomID, p.subID) {
		return ErrPermissionDenied
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return ErrRoomMessageEmpty
	}
	if len([]rune(body)) > MessageMaxLength {
		return ErrRoomMessageTooLong
	}
	for _, r := range body {
		if unicode.IsControl(r) {
			return ErrRoomMessageInvalid
		}
	}
	p.hub.Publish(RoomEvent{
		Kind: kind, RoomID: p.roomID, UserID: user.ID, Username: user.Username, Body: body, Timestamp: time.Now(),
	})
	return nil
}

// Leave ends the presence. After Leave, Evicted reports false.
func (p *Presence) Leave() {
	p.left.Store(true)
	p.cancel()
}

// Evicted reports whether the presence ended for any reason other than Leave.
// Call it only after Events has closed.
func (p *Presence) Evicted() bool { return !p.left.Load() }

type Occupant struct {
	UserID   int
	Username string
}

// RoomEventKind says what a RoomEvent is. The zero value is a spoken line.
type RoomEventKind int

const (
	EventSay RoomEventKind = iota
	EventEnter
	EventLeave
	EventEmote
)

type RoomEvent struct {
	Kind      RoomEventKind
	RoomID    int
	UserID    int
	Username  string
	Body      string
	Timestamp time.Time
}

type subscriber struct {
	user   Occupant
	events chan RoomEvent
	// cancel ends this subscription. The hub stores the same once-guarded
	// closure that it returns to the subscriber, so both the subscriber and the
	// hub can end the subscription.
	cancel func()
}

// Hub tracks who is in each room right now. The store holds the rooms
// themselves.
type Hub struct {
	mu     sync.RWMutex
	nextID uint64
	rooms  map[int]map[uint64]subscriber
}

func NewHub() *Hub {
	return &Hub{rooms: make(map[int]map[uint64]subscriber)}
}

// Join adds a member to a room. The presence ends when Leave is called or when
// the hub evicts the member, and it ends in no other way.
func (h *Hub) Join(roomID int, userID int, username string) *Presence {
	events := make(chan RoomEvent, eventBuffer)
	var once sync.Once
	h.mu.Lock()
	h.nextID++
	subID := h.nextID
	alreadyPresent := h.userPresentLocked(roomID, userID)
	if h.rooms[roomID] == nil {
		h.rooms[roomID] = make(map[uint64]subscriber)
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
				h.Publish(RoomEvent{Kind: EventLeave, RoomID: roomID, UserID: userID, Username: username, Timestamp: time.Now()})
			}
		})
	}
	h.rooms[roomID][subID] = subscriber{user: Occupant{UserID: userID, Username: username}, events: events, cancel: cancel}
	occupants := h.occupantsLocked(roomID)
	h.mu.Unlock()
	if !alreadyPresent {
		h.Publish(RoomEvent{Kind: EventEnter, RoomID: roomID, UserID: userID, Username: username, Timestamp: time.Now()})
	}
	return &Presence{Events: events, Occupants: occupants, roomID: roomID, hub: h, subID: subID, cancel: cancel}
}

// EvictUsers removes the given users from a room as if each had disconnected.
// It ends their subscriptions, so they stop receiving events, and it publishes a
// leave event for each user. EvictUsers ignores users who are not in the room.
func (h *Hub) EvictUsers(roomID int, userIDs []int) {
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
		cancel() // cancel takes the write lock, so it must not run while the read lock is held
	}
}

func (h *Hub) userPresentLocked(roomID, userID int) bool {
	for _, s := range h.rooms[roomID] {
		if s.user.UserID == userID {
			return true
		}
	}
	return false
}

func (h *Hub) occupantsLocked(roomID int) []Occupant {
	byUser := make(map[int]Occupant)
	for _, subscriber := range h.rooms[roomID] {
		byUser[subscriber.user.UserID] = subscriber.user
	}
	occupants := make([]Occupant, 0, len(byUser))
	for _, occupant := range byUser {
		occupants = append(occupants, occupant)
	}
	sort.Slice(occupants, func(i, j int) bool {
		return strings.ToLower(occupants[i].Username) < strings.ToLower(occupants[j].Username)
	})
	return occupants
}

// RoomsOf returns the IDs of the rooms the user is standing in, in order.
func (h *Hub) RoomsOf(userID int) []int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var ids []int
	for roomID := range h.rooms {
		if h.userPresentLocked(roomID, userID) {
			ids = append(ids, roomID)
		}
	}
	sort.Ints(ids)
	return ids
}

func (h *Hub) Occupants(roomID int) []Occupant {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.occupantsLocked(roomID)
}

// Has reports whether the subscription is still in the room.
func (h *Hub) Has(roomID int, subID uint64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.rooms[roomID][subID]
	return ok
}

func (h *Hub) Publish(message RoomEvent) {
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
